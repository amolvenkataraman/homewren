// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/limit"
	"homewren/internal/store"
)

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return "", herr.BadRequestf("display names are 1-100 characters")
	}
	return name, nil
}

func validPassword(pw string) error {
	if utf8.RuneCountInString(pw) < 8 || len(pw) > 1024 {
		return herr.BadRequestf("passwords need at least 8 characters")
	}
	return nil
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	m, err := s.st.GetMe(r.Context(), principal(r).User.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) updateMe(w http.ResponseWriter, r *http.Request) {
	var raw map[string]json.RawMessage
	if err := readJSON(w, r, &raw); err != nil {
		herr.Write(w, err)
		return
	}
	var u store.ProfileUpdate
	if v, ok := raw["display_name"]; ok {
		var name string
		if err := json.Unmarshal(v, &name); err != nil {
			herr.Write(w, herr.BadRequestf("display_name must be a string"))
			return
		}
		name, err := validName(name)
		if err != nil {
			herr.Write(w, err)
			return
		}
		u.DisplayName = &name
	}
	if v, ok := raw["avatar"]; ok {
		var av *string
		if err := json.Unmarshal(v, &av); err != nil {
			herr.Write(w, herr.BadRequestf("avatar must be a file id or null"))
			return
		}
		empty := ""
		if av == nil {
			av = &empty
		}
		u.Avatar = av
	}
	if v, ok := raw["voicemail"]; ok {
		if err := json.Unmarshal(v, &u.Voicemail); err != nil || u.Voicemail == nil {
			herr.Write(w, herr.BadRequestf("voicemail must be true or false"))
			return
		}
	}
	m, err := s.st.UpdateProfile(r.Context(), principal(r).User.ID, u)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct{ Old, New string }
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	// By session, never by account: someone holding a stolen session must not
	// keep the person from changing the password. Its wrong guesses count and
	// are logged like a sign-in's.
	uid, lp, place := principal(r).User.ID, principal(r).User.Addr, devicePlace(principal(r).DeviceID)
	tooMany := func(reason string, wait int) {
		limit.LogFailure("http", s.clientIP(r), lp, reason)
		herr.Write(w, &herr.Error{Code: herr.RateLimited, Message: "too many attempts, try again shortly", RetryAfter: wait})
	}
	if !s.limit.Allow("pw:" + place) {
		tooMany("rate_limited", 6)
		return
	}
	try, wait := s.fails.Begin(lp, place, true)
	if wait > 0 {
		tooMany("backoff", limit.RetryAfter(wait))
		return
	}
	defer try.Cancel()
	hash, err := s.st.PasswordHash(r.Context(), uid)
	if err != nil {
		herr.Write(w, err)
		return
	}
	ok, err := auth.CheckPassword(req.Old, hash)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if !ok {
		try.Fail()
		limit.LogFailure("http", s.clientIP(r), lp, "wrong_password")
		// 403, not 401: the session is fine, and clients treat 401 as "token gone".
		herr.Write(w, &herr.Error{Code: herr.AuthInvalid, Message: "the current password is wrong", HTTP: http.StatusForbidden})
		return
	}
	try.OK()
	if err := validPassword(req.New); err != nil {
		herr.Write(w, err)
		return
	}
	nh, err := auth.HashPassword(req.New)
	var revoked []string
	if err == nil {
		// Every other session ends, XMPP ones too, as with an admin's reset:
		// a stolen session must not outlive the password it came from.
		revoked, err = s.st.ChangePassword(r.Context(), uid, nh, principal(r).DeviceID)
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	for _, d := range revoked {
		s.hub.KillDevice(uid, d)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) myDevices(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	ds, err := s.st.Devices(r.Context(), p.User.ID, p.DeviceID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, ds)
}

func (s *Server) revokeMyDevice(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	id := r.PathValue("id")
	if err := s.st.RevokeOwnDevice(r.Context(), p.User.ID, id); err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.KillDevice(p.User.ID, id)
	w.WriteHeader(http.StatusNoContent)
}

// requireAdmin wraps an authenticated handler; the admin flag is read fresh
// on every request, so a demoted admin loses access at once.
func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, err := s.st.IsAdmin(r.Context(), principal(r).User.ID)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if !ok {
			herr.Write(w, herr.Forbiddenf("admins only"))
			return
		}
		h(w, r)
	}
}

func (s *Server) adminUsers(w http.ResponseWriter, r *http.Request) {
	us, err := s.st.AdminUsers(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	for i := range us {
		us[i].AvatarURL = s.st.AvatarURL(us[i].Avatar, principal(r).User.ID)
	}
	writeJSON(w, 200, us)
}

func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string        `json:"username"`
		Password    string        `json:"password"`
		DisplayName string        `json:"display_name"`
		Admin       bool          `json:"admin"`
		Reach       string        `json:"reach"`
		Limits      *store.Limits `json:"limits"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	lp := strings.ToLower(strings.TrimSpace(req.Username))
	if !ids.ValidUsername(lp) {
		herr.Write(w, herr.BadRequestf("usernames are 1-64 characters: a-z, 0-9, dot, underscore, hyphen, and not only dots"))
		return
	}
	if err := validPassword(req.Password); err != nil {
		herr.Write(w, err)
		return
	}
	if strings.TrimSpace(req.DisplayName) == "" {
		req.DisplayName = lp
	}
	name, err := validName(req.DisplayName)
	if err != nil {
		herr.Write(w, err)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		herr.Write(w, err)
		return
	}
	u, err := s.st.AdminCreateUser(r.Context(), lp, name, hash, req.Admin, req.Reach, req.Limits)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName *string       `json:"display_name"`
		Admin       *bool         `json:"admin"`
		Disabled    *bool         `json:"disabled"`
		Password    *string       `json:"password"`
		Reach       *string       `json:"reach"`
		Limits      *store.Limits `json:"limits"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	u := store.AdminUserUpdate{Admin: req.Admin, Disabled: req.Disabled, Reach: req.Reach, Limits: req.Limits}
	if req.DisplayName != nil {
		name, err := validName(*req.DisplayName)
		if err != nil {
			herr.Write(w, err)
			return
		}
		u.DisplayName = &name
	}
	if req.Password != nil {
		if err := validPassword(*req.Password); err != nil {
			herr.Write(w, err)
			return
		}
		h, err := auth.HashPassword(*req.Password)
		if err != nil {
			herr.Write(w, err)
			return
		}
		u.PasswordHash = &h
	}
	out, revoked, err := s.st.AdminUpdateUser(r.Context(), r.PathValue("addr"), u)
	if err != nil {
		herr.Write(w, err)
		return
	}
	for _, d := range revoked {
		s.hub.KillDevice(out.ID, d)
	}
	if req.Disabled != nil && *req.Disabled || req.Limits != nil && out.Limits.Links != "" {
		for _, a := range s.st.AgentsOf(out.ID) {
			s.hub.KillDevice(a.UserID, a.DeviceID)
		}
	}
	s.afterLeaving(r.Context(), out.ID, out.Left, out.Wake)
	writeJSON(w, 200, out)
}

func (s *Server) adminSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.st.Settings())
}

func (s *Server) adminUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req store.SettingsUpdate
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	// A server others can reach opens sign-up only when its operator said so
	// in the environment too (homewren refuses to start otherwise).
	if req.Registration != nil && *req.Registration == "open" && !s.cfg.AllowRegister && !s.cfg.Insecure && !s.cfg.OnlyThisMachine() {
		herr.Write(w, herr.Forbiddenf("open registration on a public server needs HOMEWREN_ALLOW_REGISTER=true in the server's environment"))
		return
	}
	st, err := s.st.UpdateSettings(r.Context(), req)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, st)
}
