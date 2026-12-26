// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Bots profile (spec §11): making and managing bots, the admin's oversight,
// what a bot's token may do, commands, buttons, answers to interactions and
// incoming webhooks. A bot is a program that connects in with its token,
// like any app; the server never connects to it (§5.4, §11.9).

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/store"
)

// botTokenPrefix lets secret scanners spot bot tokens (spec §11.1).
const botTokenPrefix = "hfcp_bot_"

func newSecret(prefix string) (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	tok := prefix + base64.RawURLEncoding.EncodeToString(b)
	return tok, auth.HashToken(tok), nil
}

// Bots send at most 5 messages in a burst, then 1 a second, in each
// conversation (spec §11.4): sends, answers and webhook posts.
const (
	botBurst  = 5
	botRefill = time.Second
)

// botSlow spends one of the bot's sends in a conversation, or says rate_limited.
func (s *Server) botSlow(botID, convID string) error {
	if ok, wait := s.botLimit.Take(botID + "|" + convID); !ok {
		return &herr.Error{Code: herr.RateLimited, Message: "this bot is sending too fast in this conversation", RetryAfter: wait}
	}
	return nil
}

// botDenied are endpoints a bot's token never uses (spec §11.3): sign-in
// and account settings, push, admin, calls, people and requests, making or
// managing bots, adding members, changing a conversation, invoking commands,
// pressing buttons and voting in polls.
func botDenied(pattern string) bool {
	method, path, _ := strings.Cut(pattern, " ")
	switch {
	case childAPI(pattern):
		return true
	case strings.HasPrefix(path, "/v1/auth/"), strings.Contains(path, "/later"), path == "/v1/me" && method != "GET", strings.HasPrefix(path, "/v1/me/"),
		strings.HasPrefix(path, "/v1/push/"), strings.HasPrefix(path, "/v1/admin/"),
		strings.HasPrefix(path, "/v1/calls/"), strings.HasSuffix(path, "/call"), strings.HasSuffix(path, "/pin"),
		path == "/v1/users", path == "/v1/lookup", path == "/v1/addresses", strings.HasPrefix(path, "/v1/requests"),
		path == "/v1/bots", path == "/v1/bots/{addr}", path == "/v1/bots/{addr}/token",
		pattern == "PATCH /v1/conversations/{id}", pattern == "POST /v1/conversations/{id}/members",
		pattern == "POST /v1/messages/{id}/vote",
		pattern == "POST /v1/conversations/{id}/commands", pattern == "POST /v1/messages/{id}/actions/{action}":
		return true
	}
	return false
}

// botGate runs after authentication: it marks bot principals and keeps
// them to what bots may do.
func (s *Server) botGate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := principal(r)
		b := s.st.BotOf(p.User.ID)
		if b == nil && p.Bridge == nil && p.User.Kind == "bot" {
			// A bot being deleted (gone from the registry, its devices not
			// yet revoked): its token is never a person's.
			herr.Write(w, herr.New(herr.AuthRequired, "this bot was deleted"))
			return
		}
		if b == nil || p.Bridge != nil {
			next(w, r)
			return
		}
		if botDenied(r.Pattern) {
			herr.Write(w, herr.Forbiddenf("bots can't use this endpoint"))
			return
		}
		if r.Pattern == "DELETE /v1/conversations/{id}/members/{addr}" {
			if lp, ok := s.localpart(r.PathValue("addr")); !ok || lp != b.Addr {
				herr.Write(w, herr.Forbiddenf("a bot can leave a conversation but not remove others"))
				return
			}
		}
		// A bot that sends what it reads to other hosts is an external link
		// (spec §6.11): it acts only in conversations hosted here and owned
		// by a local person. Elsewhere, to it, there's no such conversation.
		if convID, err := s.routeConv(r); err != nil {
			herr.Write(w, err)
			return
		} else if convID != "" && !(r.Method == http.MethodDelete && strings.Contains(r.Pattern, "/members/")) {
			if ok, err := s.st.BotMayAct(r.Context(), b, convID); err != nil {
				herr.Write(w, err)
				return
			} else if !ok {
				herr.Write(w, herr.NotFoundf("no such conversation"))
				return
			}
		}
		np := *p
		np.Bot = b
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &np)))
	}
}

// localpart parses an address of this server's users.
func (s *Server) localpart(addr string) (string, bool) {
	lp, dom, qualified := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	if qualified && (s.cfg.Domain == "" || dom != s.cfg.Domain) {
		return "", false
	}
	return lp, lp != ""
}

// --- making and managing (spec §11.1) ---

func (s *Server) createBot(w http.ResponseWriter, r *http.Request) {
	var in store.BotInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	tok, hash, err := newSecret(botTokenPrefix)
	if err != nil {
		herr.Write(w, err)
		return
	}
	b, err := s.st.CreateBot(r.Context(), principal(r).User, in, hash)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"bot": b, "token": tok})
}

func (s *Server) myBots(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.st.MyBots(principal(r).User.ID))
}

// botChanged wakes what a change touched and ends the bot's sessions when
// needed.
func (s *Server) botChanged(r *http.Request, res *store.BotChange) {
	if res.Kill {
		s.hub.KillDevice(res.Bot.ID, res.Bot.DeviceID)
	}
	for _, c := range res.Convs {
		s.notify(r.Context(), c, res.Bot.ID)
	}
}

func (s *Server) updateBot(w http.ResponseWriter, r *http.Request) {
	var up store.BotUpdate
	if err := readJSON(w, r, &up); err != nil {
		herr.Write(w, err)
		return
	}
	res, err := s.st.UpdateBot(r.Context(), principal(r).User, r.PathValue("addr"), up)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.botChanged(r, res)
	res.Bot.AvatarURL = s.st.AvatarURL(res.Bot.Avatar, principal(r).User.ID)
	writeJSON(w, 200, res.Bot)
}

func (s *Server) botToken(w http.ResponseWriter, r *http.Request) {
	tok, hash, err := newSecret(botTokenPrefix)
	if err != nil {
		herr.Write(w, err)
		return
	}
	b, err := s.st.SetBotToken(r.Context(), principal(r).User, r.PathValue("addr"), hash)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.KillDevice(b.ID, b.DeviceID) // sessions on the old token end
	writeJSON(w, 200, map[string]any{"bot": b, "token": tok})
}

func (s *Server) deleteBot(w http.ResponseWriter, r *http.Request) {
	res, err := s.st.DeleteBot(r.Context(), principal(r).User, r.PathValue("addr"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.botChanged(r, res)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminBots(w http.ResponseWriter, r *http.Request) {
	bs, err := s.st.AdminBots(r.Context(), principal(r).User.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, bs)
}

func (s *Server) adminUpdateBot(w http.ResponseWriter, r *http.Request) {
	var up store.AdminBotUpdate
	if err := readJSON(w, r, &up); err != nil {
		herr.Write(w, err)
		return
	}
	res, err := s.st.AdminUpdateBot(r.Context(), r.PathValue("addr"), up)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.botChanged(r, res)
	writeJSON(w, 200, res.Bot)
}

// botTarget is the bot a /bots/{addr}/… request is about: the caller's own
// bot, or the bot itself (commands and webhooks).
func (s *Server) botTarget(r *http.Request) (*store.Bot, error) {
	p := principal(r)
	if p.Bot != nil {
		if lp, ok := s.localpart(r.PathValue("addr")); !ok || lp != p.Bot.Addr {
			return nil, herr.NotFoundf("no such bot")
		}
		return p.Bot, nil
	}
	return s.st.OwnedBot(p.User.ID, r.PathValue("addr"))
}

// --- commands (spec §11.5) ---

func (s *Server) setCommands(w http.ResponseWriter, r *http.Request) {
	b, err := s.botTarget(r)
	if err != nil {
		herr.Write(w, err)
		return
	}
	var cmds []store.Command
	if err := readJSON(w, r, &cmds); err != nil {
		herr.Write(w, err)
		return
	}
	out, convs, err := s.st.SetCommands(r.Context(), b, cmds)
	if err != nil {
		herr.Write(w, err)
		return
	}
	for _, c := range convs {
		s.notify(r.Context(), c)
	}
	writeJSON(w, 200, out)
}

func (s *Server) convCommands(w http.ResponseWriter, r *http.Request) {
	out, err := s.st.ConvCommands(r.Context(), principal(r).User.ID, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) invoke(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	var in store.InvokeInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	id, created, bot, err := s.st.Invoke(r.Context(), p.User, p.DeviceID, r.PathValue("id"), in)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := 200
	if created {
		status = http.StatusCreated
		s.hub.Wake(bot)
	}
	writeJSON(w, status, map[string]string{"interaction": id})
}

// --- buttons (spec §11.6) ---

func (s *Server) press(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	id, _, bot, err := s.st.Press(r.Context(), p.User, p.DeviceID, r.PathValue("id"), r.PathValue("action"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.Wake(bot)
	writeJSON(w, http.StatusCreated, map[string]string{"interaction": id})
}

// --- answering (spec §11.7) ---

func (s *Server) respond(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if p.Bot == nil {
		herr.Write(w, herr.Forbiddenf("only the bot answers an interaction"))
		return
	}
	var in store.RespondInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	switch in.Type {
	case "message", "update", "ack":
	default:
		herr.Write(w, herr.BadRequestf(`type is "message", "update" or "ack"`))
		return
	}
	if in.Type != "ack" && in.Message == nil {
		herr.Write(w, herr.BadRequestf("message is required"))
		return
	}
	ctx := r.Context()
	ans, err := s.st.Answer(ctx, p.Bot, r.PathValue("id"), in.Txn)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if ok, err := s.st.BotMayAct(ctx, p.Bot, ans.Conv); err != nil || !ok { // spec §6.11
		herr.Write(w, herr.NotFoundf("no such interaction"))
		return
	}
	now := time.Now().UTC()
	switch in.Type {
	case "ack":
		if ans.ByActive { // only to someone still in the conversation
			frame, _ := json.Marshal(ephemeralFrame{Op: "ephemeral", Event: ephemeralEvent{Type: "interaction.updated", Conv: ans.Conv, At: now,
				Data: map[string]string{"id": ans.Ref.ID, "state": "working"}}})
			s.hub.Ephemeral([]string{ans.ByUser}, "", frame)
		}
		w.WriteHeader(http.StatusNoContent)
	case "update":
		if ans.Kind != "action" {
			herr.Write(w, herr.BadRequestf("update answers a button: it edits the message the button was on"))
			return
		}
		if err := s.botSlow(p.Bot.ID, ans.Conv); err != nil {
			herr.Write(w, err)
			return
		}
		m, err := s.st.UpdateBotMessage(ctx, p.Bot, ans.MsgID, in.Message.Body, in.Message.Actions)
		if err != nil {
			herr.Write(w, err)
			return
		}
		s.notify(ctx, ans.Conv)
		writeJSON(w, 200, m)
	case "message":
		if err := s.botSlow(p.Bot.ID, ans.Conv); err != nil {
			herr.Write(w, err)
			return
		}
		send := store.SendInput{Txn: ans.TxnOrDef, Type: in.Message.Type, Body: in.Message.Body, Fallback: in.Message.Fallback,
			Files: in.Message.Files, Interaction: &ans.Ref}
		if in.Message.Actions != nil {
			send.Actions = *in.Message.Actions
		}
		if in.Private {
			if !ans.ByActive {
				// They left the conversation or are held there: nobody to tell.
				herr.Write(w, herr.NotFoundf("the person who asked is no longer in the conversation"))
				return
			}
			// Only the person who asked sees it, on the devices connected now; never stored.
			f := false
			send.Persist = &f
			m, _, err := s.st.Ephemeral(ctx, p.User, p.DeviceID, ans.Conv, &send)
			if err != nil {
				herr.Write(w, err)
				return
			}
			ref, err := s.st.RenderInteraction(ctx, ans.Conv, ans.Ref)
			if err != nil {
				herr.Write(w, err)
				return
			}
			m.Private, m.Interaction = true, &ref
			frame, _ := json.Marshal(ephemeralFrame{Op: "ephemeral", Event: ephemeralEvent{Type: "msg.new", Conv: ans.Conv, At: m.TS.Recv, Data: m}})
			s.hub.Ephemeral([]string{ans.ByUser}, "", frame)
			writeJSON(w, http.StatusCreated, m)
			return
		}
		m, created, _, err := s.st.Send(ctx, p.User, p.DeviceID, ans.Conv, &send)
		if err != nil {
			herr.Write(w, err)
			return
		}
		status := 200
		if created {
			status = http.StatusCreated
			s.notify(ctx, ans.Conv)
			s.queueMsgPush(ans.Conv, m.ID, p.User.ID, m.N)
		}
		writeJSON(w, status, m)
	}
}

// --- webhooks (spec §11.9) ---

func (s *Server) createWebhook(w http.ResponseWriter, r *http.Request) {
	b, err := s.botTarget(r)
	if err != nil {
		herr.Write(w, err)
		return
	}
	var req struct {
		Conv string `json:"conv"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	secret, hash, err := newSecret("")
	if err != nil {
		herr.Write(w, err)
		return
	}
	hook, err := s.st.CreateWebhook(r.Context(), principal(r).User.ID, b, req.Conv, hash)
	if err != nil {
		herr.Write(w, err)
		return
	}
	hook.URL = s.cfg.PublicURL + "/v1/hooks/" + hook.ID + "/" + secret
	writeJSON(w, http.StatusCreated, hook)
}

func (s *Server) listWebhooks(w http.ResponseWriter, r *http.Request) {
	b, err := s.botTarget(r)
	if err != nil {
		herr.Write(w, err)
		return
	}
	hooks, err := s.st.Webhooks(r.Context(), b)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, hooks)
}

func (s *Server) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	b, err := s.botTarget(r)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if err := s.st.DeleteWebhook(r.Context(), b, r.PathValue("hook")); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// postWebhook is POST /hooks/{id}/{secret}: whoever holds the URL posts as
// the bot, with JSON {text, spans?, files?, txn?} or a text/plain body. No
// token: the secret in the URL is the credential.
func (s *Server) postWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, convID, err := s.st.WebhookTarget(ctx, r.PathValue("id"), auth.HashToken(r.PathValue("secret")))
	if err != nil {
		herr.Write(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Text  string          `json:"text"`
		Spans []store.Span    `json:"spans"`
		Files []store.FileRef `json:"files"`
		Txn   string          `json:"txn"`
	}
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "text/plain" {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			herr.Write(w, herr.BadRequestf("body too large"))
			return
		}
		req.Text = string(raw)
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		herr.Write(w, herr.BadRequestf("send JSON {text, spans?, files?} or a text/plain body"))
		return
	}
	if err := s.botSlow(b.ID, convID); err != nil {
		herr.Write(w, err)
		return
	}
	in := store.SendInput{Txn: req.Txn, Type: "msg.text", Files: req.Files}
	if strings.TrimSpace(req.Text) != "" || len(req.Spans) > 0 {
		in.Body = &store.Body{Text: req.Text, Spans: req.Spans}
	}
	if len(req.Files) > 0 && in.Body == nil {
		in.Type = "msg.file"
	}
	if in.Txn == "" {
		tok, _, err := newSecret("hook:")
		if err != nil {
			herr.Write(w, err)
			return
		}
		in.Txn = tok[:30]
	}
	me := store.User{ID: b.ID, Addr: b.Addr, DisplayName: b.DisplayName}
	m, created, _, err := s.st.Send(ctx, me, b.DeviceID, convID, &in)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if created {
		s.notify(ctx, convID)
		s.queueMsgPush(convID, m.ID, b.ID, m.N)
	}
	w.WriteHeader(http.StatusNoContent)
}

// botsDiscovery is discovery's "bots": who may make bots (spec §4, §11.1).
func (s *Server) botsDiscovery() map[string]any {
	return map[string]any{"create": s.st.Settings().Bots}
}
