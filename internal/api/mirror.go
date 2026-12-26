// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"homewren/internal/herr"
	"homewren/internal/hub"
	"homewren/internal/mirror"
	"homewren/internal/store"
)

// Status outside this server (spec §6.12, internal/mirror): the person's
// switch, what a bridge may know of its owner, and the exchange with other
// HFCP servers (§12.10).

// Mirror is the engine, for the XMPP server and the entrypoint.
func (s *Server) Mirror() *mirror.Mirror { return s.mirror }

// statusSharing is GET /v1/me/status-sharing.
func (s *Server) statusSharing(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !s.isPerson(p) {
		herr.Write(w, herr.Forbiddenf("presence is for people"))
		return
	}
	sh, err := s.mirror.Sharing(r.Context(), p.User.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, sh)
}

// putStatusSharing is PUT /v1/me/status-sharing {enabled}.
func (s *Server) putStatusSharing(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !s.isPerson(p) {
		herr.Write(w, herr.Forbiddenf("presence is for people"))
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if req.Enabled == nil {
		herr.Write(w, herr.BadRequestf("enabled is true or false"))
		return
	}
	if err := s.st.SetShareStatus(r.Context(), p.User.ID, *req.Enabled); err != nil {
		herr.Write(w, err)
		return
	}
	s.statusSharing(w, r)
}

// bridgeOwnerPresence is GET /v1/bridge/owner/presence?known=&timeout=:
// the owner's status, if the bridge's lock lets it know, else offline. With
// known, it answers once the state differs from it or after timeout seconds
// (at most 55).
func (s *Server) bridgeOwnerPresence(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	q := r.URL.Query()
	known := q.Get("known")
	secs, _ := strconv.Atoi(q.Get("timeout"))
	t := time.NewTimer(time.Duration(min(max(secs, 0), 55)) * time.Second)
	defer t.Stop()
	for last := known == "" || secs <= 0; ; {
		ch := s.mirror.Changed() // before looking, so no change is missed
		if b = s.st.BridgeByID(b.ID); !b.Usable() {
			herr.Write(w, herr.New(herr.BridgeOffline, "The bridge is paused."))
			return
		}
		state, err := s.mirror.Owner(r.Context(), b)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if last || state != known {
			writeJSON(w, 200, map[string]string{"state": state})
			return
		}
		select {
		case <-ch:
		case <-t.C:
			last = true
		case <-s.closing:
			last = true
		case <-r.Context().Done():
			return
		}
	}
}

// --- between HFCP servers (spec §12.10) ---

// fedStatus is one person's status in POST /fed/presence: as is the
// sender's own person (user@domain), to the receiver's (usernames).
type fedStatus struct {
	As    string   `json:"as"`
	State string   `json:"state"`
	To    []string `json:"to"`
}

type fedPresenceBody struct {
	People []fedStatus `json:"people"`
}

const maxFedStatuses = 500

// fedSource is the reporter key of a peer in the presence hub.
func fedSource(domain string) string { return "fed:" + strings.ToLower(domain) }

// sendFedPresence tells a peer the statuses its people may see.
func (s *Server) sendFedPresence(ctx context.Context, domain string, sts []mirror.Status) error {
	type key struct{ as, state string }
	at := map[key]int{}
	var body fedPresenceBody
	for _, st := range sts {
		k := key{st.As, st.State}
		i, ok := at[k]
		if !ok {
			i = len(body.People)
			at[k] = i
			body.People = append(body.People, fedStatus{As: st.As + "@" + s.cfg.Domain, State: st.State})
		}
		lp, _, _ := strings.Cut(st.To, "@")
		body.People[i].To = append(body.People[i].To, lp)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return s.fed.SendPresence(ctx, domain, b)
}

// fedPresence is POST /v1/fed/presence: a peer reports its own people's
// statuses to people here. Kept in memory for hub.BridgedTTL unless
// repeated, and shown only to those named who share an accepted
// conversation with that person.
func (s *Server) fedPresence(w http.ResponseWriter, r *http.Request, peer store.FedPeer, raw []byte) {
	var body fedPresenceBody
	if json.Unmarshal(raw, &body) != nil || len(body.People) > maxFedStatuses {
		herr.Write(w, herr.BadRequestf("malformed presence"))
		return
	}
	for _, p := range body.People {
		lp, dom, ok := strings.Cut(strings.ToLower(p.As), "@")
		if !ok || lp == "" || dom != peer.Domain || len(p.To) > maxFedStatuses {
			herr.Write(w, herr.BadRequestf("a server reports only its own people's status"))
			return
		}
		switch p.State {
		case hub.Online, hub.Idle, hub.DND, hub.Offline:
		default:
			herr.Write(w, herr.BadRequestf("state is online, idle, dnd or offline"))
			return
		}
	}
	for _, p := range body.People {
		u, ok, err := s.st.RemoteUser(r.Context(), strings.ToLower(p.As))
		if err != nil {
			herr.Write(w, err)
			return
		}
		if !ok {
			continue // nobody here knows them
		}
		aud, err := s.st.RemoteAudience(r.Context(), u.ID, p.To, p.State == hub.Offline)
		if err != nil {
			herr.Write(w, err)
			return
		}
		// One report per viewer: a peer may tell each of them at a different
		// time, and stop telling one of them only.
		for _, id := range aud {
			s.hub.Presence.SetBridged(hub.PresenceIdent{ID: u.ID, Addr: u.Addr}, fedSource(peer.Domain)+"|"+id, "", hub.View{State: p.State}, []string{id})
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
