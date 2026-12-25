// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ids makes object IDs: a type prefix plus a UUIDv7 in lowercase hex
// without dashes (spec §3).
package ids

import (
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	User         = "u_"
	Device       = "d_"
	Conversation = "c_"
	Message      = "m_"
	Call         = "k_"
	Bridge       = "b_"
	Interaction  = "i_" // a bot command or button press (spec §11.5)
	Webhook      = "w_" // a bot's incoming webhook (spec §11.9)
	Recording    = "r_" // a call recording in progress (spec §6.9)
	Later        = "l_" // a message to send later (spec §7.1)
	Open         = "o_" // a request to open a bridged chat (spec §10.5)
)

// New returns prefix + 32 hex characters of a fresh UUIDv7.
func New(prefix string) string {
	u := uuid.Must(uuid.NewV7())
	return prefix + hex.EncodeToString(u[:])
}

var (
	localpartRE = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)
	messageRE   = regexp.MustCompile(`^m_[0-9a-f]{32}$`)
	convRE      = regexp.MustCompile(`^c_[0-9a-f]{32}$`)
	callRE      = regexp.MustCompile(`^k_[0-9a-f]{32}$`)
	userRE      = regexp.MustCompile(`^u_[0-9a-f]{32}$`)
	bridgeRE    = regexp.MustCompile(`^b_[0-9a-f]{32}$`)
	fileRE      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	interRE     = regexp.MustCompile(`^i_[0-9a-f]{32}$`)
	webhookRE   = regexp.MustCompile(`^w_[0-9a-f]{32}$`)
	openRE      = regexp.MustCompile(`^o_[0-9a-f]{32}$`)
)

func ValidLocalpart(s string) bool { return localpartRE.MatchString(s) }

// ValidUsername is ValidLocalpart for a new account: not dots only, which
// mean another folder in a URL path (spec §3.1).
func ValidUsername(s string) bool { return ValidLocalpart(s) && strings.Trim(s, ".") != "" }

func ValidMessage(s string) bool     { return messageRE.MatchString(s) }
func ValidConv(s string) bool        { return convRE.MatchString(s) }
func ValidFile(s string) bool        { return fileRE.MatchString(s) }
func ValidCall(s string) bool        { return callRE.MatchString(s) }
func ValidUser(s string) bool        { return userRE.MatchString(s) }
func ValidBridge(s string) bool      { return bridgeRE.MatchString(s) }
func ValidInteraction(s string) bool { return interRE.MatchString(s) }
func ValidWebhook(s string) bool     { return webhookRE.MatchString(s) }
func ValidOpen(s string) bool        { return openRE.MatchString(s) }

// --- bridged addresses (spec §3.2, §10.3) ---

var (
	netRE        = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	bridgeUserRE = regexp.MustCompile(`^\*[a-z0-9-]{1,32}/[^\s/@*]{1,100}$`)
)

// ValidNet is a bridge's network code: lowercase [a-z0-9-]{1,32}.
func ValidNet(s string) bool { return netRE.MatchString(s) }

// MaxBridgedID is the longest id after the network's "/" (in characters).
const MaxBridgedID = 200

// SplitBridged splits a bridged person's address, <net>/<id>, into its
// network code and id. The id is opaque: 1-200 characters with no
// whitespace, control characters or "@" (§10.3). The address must already
// be in canonical form (see CanonBridged).
func SplitBridged(s string) (net, id string, ok bool) {
	net, id, ok = strings.Cut(s, "/")
	if !ok || !netRE.MatchString(net) || !validBridgedID(id) {
		return "", "", false
	}
	return net, id, true
}

func validBridgedID(id string) bool {
	if id == "" || utf8.RuneCountInString(id) > MaxBridgedID || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '@' || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

// CanonBridged puts a bridged address in canonical form: lowercase, and a
// leading "@" of the id dropped (matrix/@bob:matrix.org is
// matrix/bob:matrix.org). It doesn't validate.
func CanonBridged(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if net, id, ok := strings.Cut(s, "/"); ok {
		return net + "/" + strings.TrimPrefix(id, "@")
	}
	return s
}

// ValidBridged reports whether s is a canonical bridged person's address.
func ValidBridged(s string) bool { _, _, ok := SplitBridged(s); return ok }

// ValidBridgeUser reports whether s is a bridge's own user's address,
// *<net>/<owner> (or *<net>/!<bridge id> for one without an owner).
func ValidBridgeUser(s string) bool { return bridgeUserRE.MatchString(s) }

// BridgeUser is the address of a bridge's own user (§10.1).
func BridgeUser(net, owner string) string { return "*" + net + "/" + owner }

// ValidUserLocal reports whether s is the local part of any user address
// of a server: a username, a bridged person or a bridge's own user.
func ValidUserLocal(s string) bool {
	return ValidLocalpart(s) || ValidBridged(s) || ValidBridgeUser(s)
}

// IsBridgedForm reports whether s has the shape of a bridged or bridge
// address (it contains "/" or starts with "*"), valid or not.
func IsBridgedForm(s string) bool { return strings.ContainsRune(s, '/') || strings.HasPrefix(s, "*") }
