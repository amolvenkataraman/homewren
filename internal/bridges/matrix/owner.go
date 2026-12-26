// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/mxid"
)

// This file handles what comes from the owner alone: "matrix/<target>" typed
// in New chat (bridge.open, spec §10.5), and commands in their chat with the
// bridge's own user, *matrix/<owner> (§10.1).

// onOpen answers a bridge.open: the owner typed matrix/<target> in New chat.
// A Matrix user ID opens (or reuses) a DM with them; rooms are refused with
// a message. Callers hold g.mu.
func (g *Gateway) onOpen(ctx context.Context, ev hfcp.Event) error {
	var od hfcp.OpenData
	if err := json.Unmarshal(ev.Data, &od); err != nil {
		return err
	}
	if od.ID == "" {
		return nil
	}
	if exp, err := time.Parse(time.RFC3339, od.ExpiresAt); err == nil && time.Now().After(exp) {
		return nil // the person already had an answer (§10.5)
	}
	conv, code, msg := g.open(ctx, od.ID, od.Target)
	if code != "" {
		g.log.Info("couldn't open a Matrix chat", "target", od.Target, "code", code, "reason", msg)
	}
	err := g.hfcp.AnswerOpen(ctx, od.ID, conv, code, msg)
	if hfcp.IsCode(err, "not_found") {
		return nil // expired meanwhile
	}
	return err
}

// open resolves a target and returns the portal, or an error code and a
// message for the person (§10.5).
func (g *Gateway) open(ctx context.Context, openID, target string) (conv, code, msg string) {
	kind, ident, err := mxid.ParseTarget(target)
	if err != nil {
		return "", "bad_request", err.Error()
	}
	if kind != mxid.TargetUser {
		return "", "bridge.not_allowed", "Opening Matrix rooms from HFCP isn't supported yet. Ask someone in " + ident +
			" to invite your Matrix account, or type a person's Matrix ID, such as bob:matrix.org."
	}
	a := g.ownerAcct()
	if a == nil {
		return "", "bridge.unreachable", "The Matrix bridge isn't logged in. Log it in in Settings › Bridges first."
	}
	user := id.UserID(ident)
	if user == a.cli.UserID {
		return "", "bad_request", ident + " is your own Matrix account."
	}
	// Does the person exist? A server may refuse profile lookups for
	// people who share no room (M_FORBIDDEN): then the invitation decides.
	name := ""
	prof, err := a.cli.GetProfile(ctx, user)
	switch {
	case err == nil:
		name = prof.DisplayName
	case errors.Is(err, mautrix.MNotFound):
		return "", "bridge.not_found", "There's no Matrix user " + ident + "."
	case unreachable(err):
		return "", "bridge.unreachable", "The Matrix homeserver can't be reached right now. Try again later."
	default:
		g.log.Info("Matrix profile lookup failed; inviting anyway", "user", user, "err", err)
	}
	conv, err = g.openDirect(ctx, a, user, name, openID)
	switch {
	case err == nil:
		return conv, "", ""
	case hfcp.IsCode(err, "reach.denied"):
		return "", "reach.denied", "Your contact rules don't allow this chat."
	case errors.Is(err, mautrix.MNotFound):
		return "", "bridge.not_found", "There's no Matrix user " + ident + "."
	case unreachable(err):
		return "", "bridge.unreachable", "The Matrix homeserver can't be reached right now. Try again later."
	}
	return "", "bridge.not_allowed", "Matrix refused to start the chat (" + err.Error() + ")."
}

// unreachable reports whether a Matrix error means the homeserver (or homewren)
// couldn't be reached or failed, rather than refusing.
func unreachable(err error) bool {
	var me mautrix.HTTPError
	if errors.As(err, &me) {
		return me.Response == nil || me.Response.StatusCode >= 500
	}
	return transient(err)
}

// onOwnerChat handles a message in a conversation that isn't a portal. In
// the owner's chat with the bridge's own user, the owner's messages are
// commands; anything else is ignored. Logging in never happens in chat
// (review finding 5): a password typed there would be stored as a message.
// Callers hold g.mu.
func (g *Gateway) onOwnerChat(ctx context.Context, ev hfcp.Event) error {
	var m hfcp.Message
	if err := json.Unmarshal(ev.Data, &m); err != nil {
		return err
	}
	if hfcp.Bare(m.From.Addr) != g.Owner() || m.Body == nil || m.Deleted || m.Origin != nil || m.Txn != "" {
		return nil
	}
	if device := g.st.BridgeDevice(); device != "" && m.From.Device == device {
		return nil
	}
	if done, err := g.st.Marked(ctx, markCmd, m.ID); err != nil || done {
		return err
	}
	ok, err := g.isBotChat(ctx, ev.Conv)
	if err != nil || !ok {
		return err
	}
	// A command is acted on once, and only while it is fresh.
	if t, err := time.Parse(time.RFC3339Nano, m.TS.Recv); err == nil && time.Since(t) > time.Hour {
		return nil
	}
	reply := g.command(ctx, strings.TrimSpace(m.Body.Text))
	if err := g.st.MarkNow(ctx, markCmd, m.ID); err != nil {
		return err
	}
	if reply == "" {
		return nil
	}
	if _, err := g.hfcp.Send(ctx, ev.Conv, "", hfcp.SendRequest{Txn: "cmd." + m.ID, Type: "msg.text", Body: &hfcp.Body{Text: reply}}); err != nil {
		g.log.Warn("answering the owner failed", "err", err)
	}
	return nil
}

// isBotChat reports whether conv is the owner's direct chat with the
// bridge's own user.
func (g *Gateway) isBotChat(ctx context.Context, conv string) (bool, error) {
	g.botMu.Lock()
	ok, known := g.botChats[conv]
	g.botMu.Unlock()
	if known {
		return ok, nil
	}
	c, err := g.hfcp.GetConversation(ctx, conv)
	if err != nil {
		if transient(err) {
			return false, err
		}
		return false, nil
	}
	ok = false
	if c.Type == "direct" {
		for _, mem := range c.Members {
			if hfcp.Bare(mem.Addr) == g.bot() {
				ok = true
			}
		}
	}
	g.botMu.Lock()
	g.botChats[conv] = ok
	g.botMu.Unlock()
	return ok, nil
}

// tellOwner posts a notice in the owner's chat with the bridge's own user,
// opening that chat if needed.
func (g *Gateway) tellOwner(ctx context.Context, text string) error {
	conv := g.st.OwnerDM()
	if conv == "" {
		c, err := g.hfcp.CreateDirect(ctx, g.Owner())
		if err != nil {
			return err
		}
		conv = c.ID
		if err := g.st.SetOwnerDM(ctx, conv); err != nil {
			return err
		}
	}
	_, err := g.hfcp.Send(ctx, conv, "", hfcp.SendRequest{Txn: "note." + shortHash(text, time.Now().Format("2006-01-02T15")), Type: "msg.text", Body: &hfcp.Body{Text: text}})
	return err
}

const helpText = `Commands:
• status: what the bridge is logged in as

To log in, log out or change the Matrix account, use Settings › Bridges in the HFCP app: never type a password here.

To chat with someone on Matrix, type matrix/ and their Matrix ID in New chat, such as matrix/bob:matrix.org. Other people you add to your Matrix group chats are sent through your account, with their name in front.`

// command runs one of the owner's commands and returns the answer.
func (g *Gateway) command(ctx context.Context, text string) string {
	word, _, _ := strings.Cut(text, " ")
	switch strings.ToLower(strings.TrimLeft(word, "/!")) {
	case "":
		return ""
	case "help", "?":
		return helpText
	case "status":
		return g.statusText()
	case "login", "logout":
		return "Logging in and out is in Settings › Bridges in the HFCP app, so no password is ever sent as a message. If you typed a password here, delete that message now."
	}
	return "I don't know “" + word + "”. Send help for the commands."
}

func (g *Gateway) statusText() string {
	sa := g.st.Account()
	if sa == nil || g.account() == nil {
		return "Not logged in to Matrix. Log in in Settings › Bridges."
	}
	s := fmt.Sprintf("Logged in as %s (device %s) on %s. Encryption on. %d Matrix chats.", sa.UserID, sa.DeviceID, sa.Homeserver, len(g.st.Portals()))
	if sa.Problem != "" {
		s += " Problem: " + sa.Problem
	}
	return s
}

// Logout logs the bridge's device out of Matrix and stops the account.
// Portals stay; they wait for the next login.
func (g *Gateway) Logout(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	a := g.account()
	if a != nil {
		g.ShowOffline(ctx)
		if _, err := a.cli.Logout(ctx); err != nil && !errors.Is(err, mautrix.MUnknownToken) {
			if unreachable(err) {
				return fmt.Errorf("the Matrix homeserver can't be reached, so the device is still logged in: %w", err)
			}
			g.log.Warn("Matrix logout", "err", err)
		}
	}
	g.Stop()
	return g.st.DeleteAccount(ctx)
}
