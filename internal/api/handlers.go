// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"unicode/utf8"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/limit"
	"homewren/internal/store"
)

// --- accounts (spec §5) ---

type registerReq struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.st.RegistrationOpen() {
		herr.Write(w, herr.Forbiddenf("registration is closed"))
		return
	}
	if !s.limit.Allow("reg:" + limit.IPKey(s.clientIP(r))) {
		herr.Write(w, &herr.Error{Code: herr.RateLimited, Message: "too many attempts, try again shortly", RetryAfter: 6})
		return
	}
	var req registerReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	lp := strings.ToLower(strings.TrimSpace(req.Username))
	if !ids.ValidUsername(lp) {
		herr.Write(w, herr.BadRequestf("usernames are 1-64 characters: a-z, 0-9, dot, underscore, hyphen, and not only dots"))
		return
	}
	if n := utf8.RuneCountInString(req.Password); n < 8 || len(req.Password) > 1024 {
		herr.Write(w, herr.BadRequestf("passwords need at least 8 characters"))
		return
	}
	name := strings.TrimSpace(req.DisplayName)
	if name == "" {
		name = lp
	}
	if utf8.RuneCountInString(name) > 100 {
		herr.Write(w, herr.BadRequestf("display name is too long"))
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		herr.Write(w, err)
		return
	}
	u, err := s.st.CreateUser(r.Context(), lp, name, hash)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

type loginReq struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"` // mobile, desktop or web (spec §6.12)
	// KnownDevice is the hex SHA-256 of a token this account got on this
	// device before, also one that has ended: proof that the person signed in
	// here, so others' wrong guesses don't make them wait (spec §5).
	KnownDevice string `json:"known_device"`
}

// signInPlace is what a password check counts against: the device, if it
// proves the account signed in on it before, else the address. known: the
// account signed in from there, so guesses made elsewhere don't matter.
func (s *Server) signInPlace(ctx context.Context, lp, ip, proof string) (place string, known bool, err error) {
	if h, err := hex.DecodeString(proof); err == nil && len(h) == sha256.Size {
		dev, err := s.st.DeviceOnce(ctx, lp, h)
		if err != nil {
			return "", false, err
		}
		if dev != "" {
			return devicePlace(dev), true, nil
		}
	}
	place = limit.IPKey(ip)
	known, err = s.st.KnownPlace(ctx, lp, place)
	return place, known, err
}

func devicePlace(dev string) string { return "device " + dev }

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	ip := s.clientIP(r)
	lp := strings.ToLower(strings.TrimSpace(req.Username))
	tooMany := func(reason string, wait int) {
		limit.LogFailure("http", ip, lp, reason)
		herr.Write(w, &herr.Error{Code: herr.RateLimited, Message: "too many attempts, try again shortly", RetryAfter: wait})
	}
	// Per address (IPv6 by /64) or known device, then per account: the same
	// answer for accounts that don't exist, so it reveals nothing.
	place, known, err := s.signInPlace(r.Context(), lp, ip, req.KnownDevice)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if !s.limit.Allow("login:" + place) {
		tooMany("rate_limited", 6)
		return
	}
	try, wait := s.fails.Begin(lp, place, known)
	if wait > 0 {
		tooMany("backoff", limit.RetryAfter(wait))
		return
	}
	defer try.Cancel()
	busy := func() {
		limit.LogFailure("http", ip, lp, "busy")
		herr.Write(w, auth.ErrBusy)
	}
	u, hash, disabled, err := s.st.Credentials(r.Context(), lp)
	if err != nil {
		if e := herr.As(err); e != nil && e.Code == herr.AuthInvalid {
			if auth.VerifyDummy(req.Password) != nil { // same cost as a real check
				busy()
				return
			}
			try.Fail()
			limit.LogFailure("http", ip, lp, "unknown_user")
		}
		herr.Write(w, err)
		return
	}
	ok, err := auth.CheckPassword(req.Password, hash)
	if err != nil {
		busy()
		return
	}
	if !ok {
		try.Fail()
		limit.LogFailure("http", ip, lp, "wrong_password")
		herr.Write(w, herr.New(herr.AuthInvalid, "wrong username or password"))
		return
	}
	try.OK()
	if disabled { // only after the password check, so it reveals nothing to guessers
		limit.LogFailure("http", ip, lp, "disabled")
		herr.Write(w, herr.New(herr.AuthDisabled, "this account is disabled"))
		return
	}
	if !validPlatform(req.Platform) {
		herr.Write(w, herr.BadRequestf("platform is mobile, desktop or web"))
		return
	}
	name := strings.TrimSpace(req.DeviceName)
	if name == "" {
		name = "device"
	}
	if utf8.RuneCountInString(name) > 100 {
		name = string([]rune(name)[:100])
	}
	tok, th, err := auth.NewToken()
	if err != nil {
		herr.Write(w, err)
		return
	}
	dev, err := s.st.CreateDevice(r.Context(), u.ID, hash, name, th, req.Platform)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.st.NotePlace(r.Context(), u.ID, limit.IPKey(ip))
	writeJSON(w, 200, map[string]any{"token": tok, "device": map[string]string{"id": dev, "name": name}, "user": u})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if err := s.st.RevokeDevice(r.Context(), p.DeviceID); err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.KillDevice(p.User.ID, p.DeviceID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) users(w http.ResponseWriter, r *http.Request) {
	if principal(r).Bridge != nil { // bridges can't list people (spec §10.6); bridgeAct refuses it too
		herr.Write(w, herr.Forbiddenf("bridges can't list people"))
		return
	}
	us, err := s.st.SearchUsers(r.Context(), principal(r).User.ID, r.URL.Query().Get("q"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	if us == nil {
		us = []store.User{}
	}
	writeJSON(w, 200, us)
}

func (s *Server) sync(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r, "limit", 50, 1, 200)
	if err != nil {
		herr.Write(w, err)
		return
	}
	res, err := s.st.Sync(r.Context(), principal(r).User.ID, int(limit))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// --- conversations (spec §6.2-§6.4) ---

type createConvReq struct {
	Type    string   `json:"type"`
	Members []string `json:"members"`
	Title   *string  `json:"title"`
	// Target opens a bridged chat, <net>/<text> (spec §10.5).
	Target string `json:"target"`
}

func (s *Server) createConv(w http.ResponseWriter, r *http.Request) {
	var req createConvReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if req.Target != "" {
		if req.Type != "" || len(req.Members) > 0 || req.Title != nil {
			herr.Write(w, herr.BadRequestf("target opens a bridged chat on its own: no type, members or title"))
			return
		}
		s.openBridged(w, r, req.Target) // bridges_open.go
		return
	}
	// A person's direct chat with someone on a bridged network means the
	// same as target, unless they already have one (spec §10.5).
	if p := principal(r); p.Bridge == nil && req.Type == "direct" && len(req.Members) == 1 {
		if lp, bridged := s.st.LocalBridged(req.Members[0]); bridged {
			id, err := s.st.ExistingDirect(r.Context(), p.User, lp)
			if err != nil {
				herr.Write(w, err)
				return
			}
			if id == "" {
				s.openBridged(w, r, lp)
				return
			}
			c, err := s.st.GetConversation(r.Context(), p.User.ID, id)
			if err != nil {
				herr.Write(w, err)
				return
			}
			writeJSON(w, http.StatusOK, c)
			return
		}
	}
	if len(req.Members) > s.st.Settings().GroupLimit+1 {
		herr.Write(w, herr.New(herr.GroupSize, "group would exceed the size limit"))
		return
	}
	if err := s.bridgeCheckMembers(r.Context(), principal(r), "", req.Members); err != nil {
		herr.Write(w, err)
		return
	}
	c, created, _, err := s.st.CreateConversation(r.Context(), principal(r).User, req.Type, req.Members, req.Title)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := 200
	if created {
		status = http.StatusCreated
		s.notify(r.Context(), c.ID)
	} else {
		s.fedAccepted(c) // starting a chat that was a request accepts it
	}
	writeJSON(w, status, c)
}

func (s *Server) listConvs(w http.ResponseWriter, r *http.Request) {
	cs, err := s.st.ListConversations(r.Context(), principal(r).User.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, cs)
}

func (s *Server) getConv(w http.ResponseWriter, r *http.Request) {
	c, err := s.st.GetConversation(r.Context(), principal(r).User.ID, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) updateConv(w http.ResponseWriter, r *http.Request) {
	var req store.ConvUpdate
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if principal(r).Bridge != nil && (req.Federation != nil || req.FederationPeers != nil || req.History != nil) {
		herr.Write(w, herr.Forbiddenf("a bridge can rename a conversation but not change its federation or history"))
		return
	}
	c, seq, err := s.st.UpdateConversation(r.Context(), principal(r).User, r.PathValue("id"), req)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if seq > 0 {
		s.notify(r.Context(), c.ID)
	}
	writeJSON(w, 200, c)
}

type addrReq struct {
	Addr string `json:"addr"`
}

func (s *Server) addMember(w http.ResponseWriter, r *http.Request) {
	var req addrReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if err := s.bridgeCheckMembers(r.Context(), principal(r), r.PathValue("id"), []string{req.Addr}); err != nil {
		herr.Write(w, err)
		return
	}
	c, seq, err := s.st.AddMember(r.Context(), principal(r).User, r.PathValue("id"), req.Addr)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if seq > 0 {
		s.notify(r.Context(), c.ID)
	}
	writeJSON(w, 200, c)
}

func (s *Server) removeMember(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	if p := principal(r); p.Bridge != nil {
		if err := s.bridgeCheckMembers(r.Context(), p, convID, []string{r.PathValue("addr")}); err != nil {
			herr.Write(w, err)
			return
		}
	}
	c, removed, _, err := s.st.RemoveMember(r.Context(), principal(r).User, convID, r.PathValue("addr"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.notify(r.Context(), convID, removed)
	if c == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, 200, c)
}
