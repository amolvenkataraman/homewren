// SPDX-License-Identifier: AGPL-3.0-or-later

// Package herr defines the protocol's error codes (spec §9) so every layer
// can return them and the API layer can map them to HTTP.
package herr

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
)

// Error is a protocol error with a spec code and a human-readable message.
type Error struct {
	Code       string
	Message    string
	HTTP       int // overrides Status(Code) when set
	RetryAfter int // seconds; rate_limited errors carry it (spec §9)
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// New returns a protocol error.
func New(code, msg string) *Error { return &Error{Code: code, Message: msg} }

// Codes from spec §9.
const (
	AuthRequired        = "auth.required"
	AuthInvalid         = "auth.invalid"
	NotFound            = "not_found"
	Forbidden           = "forbidden"
	PolicyRestricted    = "policy.restricted"
	GroupSize           = "limit.group_size"
	UploadSize          = "limit.upload_size"
	UploadQuota         = "limit.upload_quota" // the account's uploads would pass the server's per-account cap (§6.6)
	ConflictTxn         = "conflict.txn"
	EventsResync        = "events.resync" // the cursor is past the server's last seq (restored from a backup): start again from GET /sync (§8)
	ConflictUsername    = "conflict.username"
	ConflictCall        = "conflict.call" // the person, or the conversation, has a call already (§10.11)
	FederationNoDomain  = "federation.no_domain"
	TransportInsecure   = "transport.insecure"
	TransportThirdParty = "transport.third_party"
	AuthDisabled        = "auth.disabled"
	BadRequest          = "bad_request"
	RateLimited         = "rate_limited"
	BridgeActAs         = "bridge.act_as"      // a bridge acted as someone other than its owner or its network's people, or outside its portals (§10.2)
	BridgeNone          = "bridge.none"        // no bridge of yours for that network (§10.5)
	BridgePending       = "bridge.pending"     // the bridge waits for an admin's approval (§10.1)
	BridgeOffline       = "bridge.offline"     // the bridge is paused or didn't answer in time (§10.5)
	BridgeNotFound      = "bridge.not_found"   // the bridge found no such person or chat (§10.5)
	BridgeNotAllowed    = "bridge.not_allowed" // the network or the person doesn't allow it (§10.5)
	BridgeUnreachable   = "bridge.unreachable" // the bridge can't reach its network now (§10.5)
	BridgeLogin         = "bridge.login"       // a built-in bridge's network refused the login (§10.10)
	ConflictImport      = "conflict.import"    // backfill after a portal's first live message (§10.4)
	ConflictLater       = "conflict.later"     // a message to send later is being sent, or was tried (§7.1)
	BotNotAllowed       = "bot.not_allowed"    // can't add this bot here, or it may not join yet (§11.1, §11.3)
	Internal            = "internal"
)

// Status maps a code to its HTTP status.
func Status(code string) int {
	switch code {
	case AuthRequired, AuthInvalid:
		return http.StatusUnauthorized
	case NotFound, BridgeNone, BridgeNotFound:
		return http.StatusNotFound
	case BridgeOffline:
		return http.StatusServiceUnavailable
	case BridgeUnreachable:
		return http.StatusBadGateway
	case Forbidden, PolicyRestricted, TransportInsecure, TransportThirdParty, AuthDisabled, BridgeActAs, BotNotAllowed, BridgePending, BridgeNotAllowed:
		return http.StatusForbidden
	case GroupSize, ConflictTxn, ConflictUsername, ConflictCall, FederationNoDomain, ConflictImport, ConflictLater, EventsResync:
		return http.StatusConflict
	case UploadSize, UploadQuota:
		return http.StatusRequestEntityTooLarge
	case BadRequest, BridgeLogin:
		return http.StatusBadRequest
	case RateLimited:
		return http.StatusTooManyRequests
	}
	return http.StatusInternalServerError
}

// As extracts a protocol error, or nil.
func As(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return nil
}

// Helpers for the common cases.
func NotFoundf(msg string) *Error   { return New(NotFound, msg) }
func Forbiddenf(msg string) *Error  { return New(Forbidden, msg) }
func BadRequestf(msg string) *Error { return New(BadRequest, msg) }

// Write sends err as {"error":{"code","message"}}. Errors that aren't protocol
// errors become a generic 500 and are logged.
func Write(w http.ResponseWriter, err error) {
	e := As(err)
	var db interface{ SQLState() string } // a Postgres error
	if e == nil && errors.As(err, &db) && (db.SQLState() == "22021" || db.SQLState() == "22P05") {
		e = BadRequestf("text can't contain NUL characters")
	}
	if e == nil {
		log.Printf("internal error: %v", err)
		e = New(Internal, "internal error")
	}
	status := Status(e.Code)
	if e.HTTP != 0 {
		status = e.HTTP
	}
	body := map[string]any{"code": e.Code, "message": e.Message}
	if e.Code == RateLimited {
		ra := e.RetryAfter
		if ra < 1 {
			ra = 1
		}
		body["retry_after"] = ra
		w.Header().Set("Retry-After", strconv.Itoa(ra))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": body})
}
