// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Federation profile (spec §12): admin pairing endpoints, the
// server-to-server API under /v1/fed/, and forwarding of client writes in
// conversations hosted on another server. Clients only ever talk to their
// own server: a write in a replica goes to the host, and comes back through
// the host's feed as a local event.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"homewren/internal/fed"
	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/limit"
	"homewren/internal/media"

	"homewren/internal/store"
	"homewren/internal/thirdparty"
)

// FedOptions configure EnableFederation.
type FedOptions struct {
	Mode         string         // closed | open | both
	URL          string         // this server's API base for peers (default PublicURL + "/v1")
	RootCAs      *x509.CertPool // extra roots for peers' TLS (nil: the system's)
	VerifyDomain bool           // check a pairing peer's domain through its discovery document
	DiscoveryURL func(domain string) string
	Acquaintance time.Duration // how long an unknown open-tier server is pulled from after a contact (default 10 min)
	PollTimeout  time.Duration
	// OpenAllowPrivate: open-tier peers may be at private addresses (tests only).
	OpenAllowPrivate bool
}

// SetFederationFallback lets addresses on domains without an HFCP server be
// reached another way (XMPP server to server). A no-op when federation is off.
func (s *Server) SetFederationFallback(fn fed.FallbackFunc) {
	if s.fed != nil {
		s.fed.SetFallback(fn)
	}
}

// EnableFederation turns on the Federation profile: it loads (or makes) the
// server's federation key and starts pulling from every peer until ctx ends.
func (s *Server) EnableFederation(ctx context.Context, o FedOptions) error {
	if s.cfg.Domain == "" {
		return errors.New("federation needs a server domain (HOMEWREN_DOMAIN)")
	}
	switch o.Mode {
	case fed.ModeClosed, fed.ModeOpen, fed.ModeBoth:
	default:
		return errors.New("federation mode must be closed, open or both")
	}
	if o.URL == "" {
		o.URL = s.cfg.PublicURL + "/v1"
	}
	if !strings.HasPrefix(o.URL, "https://") {
		return errors.New("the federation URL must be https:// (server-to-server traffic is always TLS)")
	}
	if err := thirdparty.CheckURL(o.URL, "federate from"); errors.Is(err, thirdparty.ErrThirdParty) {
		return err
	}
	seed, err := s.st.Secret(ctx, "fed_key", fed.NewSeed)
	if err != nil {
		return err
	}
	id, err := fed.IdentityFromSeed(seed)
	if err != nil {
		return err
	}
	f := fed.New(s.st, s.disk, id, fed.Options{Domain: s.cfg.Domain, URL: o.URL, Mode: o.Mode, RootCAs: o.RootCAs,
		VerifyDomain: o.VerifyDomain, DiscoveryURL: o.DiscoveryURL, UploadMax: s.cfg.UploadMax, FilesMax: s.cfg.UploadQuota, PollTimeout: o.PollTimeout, OpenAllowPrivate: o.OpenAllowPrivate, Acquaintance: o.Acquaintance})
	f.ClientIP = s.clientIP
	f.OnApplied = func(res *store.Applied) { s.fedApplied(ctx, res) }
	s.fed = f
	s.mirror.SetSender(store.ShareHFCP, s.sendFedPresence) // mirror.go
	return f.Start(ctx)
}

// fedWake wakes peers long-polling this server's feed.
func (s *Server) fedWake() {
	if s.fed != nil {
		s.fed.Wake()
	}
}

func (s *Server) fedOff() error {
	if s.cfg.Domain == "" {
		return herr.New(herr.FederationNoDomain, "this server has no domain; federation needs one")
	}
	return herr.Forbiddenf("federation is off on this server (HOMEWREN_FEDERATION)")
}

// setFeatures records what this server implements (spec §2.1): the base
// set, search, and calls when the Calls profile is on.
func (s *Server) setFeatures() {
	f := append(append([]string{}, store.BaseFeatures...), store.FeatSearch, store.FeatBots)
	f = append(f, store.FeatPins)
	f = append(f, store.CardFeatures...)
	f = append(f, store.FeatLater)
	if s.media != nil {
		f = append(f, store.FeatCalls)
	}
	s.st.SetFeatures(f)
}

// fedFeatures is what this server carries across servers: its own features
// that federation v0.1 can carry.
func (s *Server) fedFeatures() []string {
	have := map[string]bool{}
	for _, f := range s.st.Features() {
		have[f] = true
	}
	out := []string{}
	for _, f := range store.FedFeatures {
		if have[f] {
			out = append(out, f)
		}
	}
	return out
}

// fedInfo is GET /fed/info: version and the features carried across servers.
func (s *Server) fedInfo(w http.ResponseWriter, r *http.Request, _ store.FedPeer, _ []byte) {
	writeJSON(w, 200, fed.Info{Version: fed.ProtocolVersion, Features: append(s.fedFeatures(), store.FeatPresence)})
}

// fedDiscovery adds versions and features, and the Federation profile, to discovery.
func (s *Server) fedDiscovery(d map[string]any) {
	d["version"] = fed.ProtocolVersion
	d["features"] = s.st.Features()
	if s.fed == nil {
		return
	}
	if p, ok := d["profiles"].([]string); ok {
		d["profiles"] = append(p, "federation")
	}
	pub := s.fed.Identity().Pub
	tiers := []string{}
	switch s.fed.Mode() {
	case fed.ModeClosed:
		tiers = []string{"paired"}
	case fed.ModeOpen:
		tiers = []string{"open"}
	case fed.ModeBoth:
		tiers = []string{"paired", "open"}
	}
	d["federation"] = map[string]any{"key": fed.KeyString(pub), "fingerprint": fed.Fingerprint(pub), "url": s.fed.URL(), "tiers": tiers,
		"features": s.fedFeatures()}
}

// peerWarnings: peers on warned hosts (tunnels, cloud) are allowed and shown.
func (s *Server) peerWarnings() []Warning {
	if s.fed == nil {
		return nil
	}
	peers, err := s.st.FedPeers(context.Background())
	if err != nil {
		return nil
	}
	var ws []Warning
	for _, p := range peers {
		if p.Status != "paired" {
			continue
		}
		if e, ok := thirdparty.WarningURL(p.URL); ok {
			w := listWarning("peer", hostOf(p.URL), e)
			w.Why = "The federated server " + p.Domain + " is reached through " + e.Host + ". " + w.Why
			ws = append(ws, w)
		} else if p.Via != nil && *p.Via != "" {
			ws = append(ws, Warning{About: "peer", Host: hostOf(p.URL), Provider: *p.Via, Category: ProxyCategory, Level: thirdparty.Compromised,
				Why: "The federated server " + p.Domain + " sits behind " + *p.Via + ", which terminates TLS in front of it and can read every message."})
		}
	}
	return ws
}

// --- admin: pairing and peers (spec §12.2) ---

type peerView struct {
	store.FedPeer
	Key         string   `json:"key"`
	Fingerprint string   `json:"fingerprint"`
	Warning     *Warning `json:"warning,omitempty"`
}

func viewPeer(p store.FedPeer) peerView {
	v := peerView{FedPeer: p, Key: fed.KeyString(p.Key), Fingerprint: fed.Fingerprint(p.Key)}
	if e, ok := thirdparty.WarningURL(p.URL); ok {
		w := listWarning("peer", hostOf(p.URL), e)
		v.Warning = &w
	}
	return v
}

func (s *Server) fedCreateInvite(w http.ResponseWriter, r *http.Request) {
	if s.fed == nil {
		herr.Write(w, s.fedOff())
		return
	}
	if s.fed.Mode() == fed.ModeOpen {
		herr.Write(w, herr.Forbiddenf("pairing is off: HOMEWREN_FEDERATION is open"))
		return
	}
	inv, exp, err := s.fed.CreateInvite(r.Context(), principal(r).User.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invite": inv.Encode(), "url": inv.URL, "domain": inv.Domain,
		"fingerprint": fed.Fingerprint(s.fed.Identity().Pub), "expires_at": exp})
}

func (s *Server) fedListPeers(w http.ResponseWriter, r *http.Request) {
	if s.fed == nil {
		herr.Write(w, s.fedOff())
		return
	}
	peers, err := s.st.FedPeers(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	out := make([]peerView, 0, len(peers))
	for _, p := range peers {
		out = append(out, viewPeer(p))
	}
	writeJSON(w, 200, out)
}

func (s *Server) fedAddPeer(w http.ResponseWriter, r *http.Request) {
	if s.fed == nil {
		herr.Write(w, s.fedOff())
		return
	}
	var req struct {
		Invite string `json:"invite"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	p, err := s.fed.Pair(r.Context(), req.Invite)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewPeer(p))
}

func (s *Server) fedPatchPeer(w http.ResponseWriter, r *http.Request) {
	if s.fed == nil {
		herr.Write(w, s.fedOff())
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	d := strings.ToLower(r.PathValue("domain"))
	if err := s.st.SetFedPeerStatus(r.Context(), d, req.Status); err != nil {
		herr.Write(w, err)
		return
	}
	if req.Status == "paired" {
		s.fed.EnsureLoop(d)
	} else {
		s.fed.StopLoop(d)
		s.hub.Presence.DropSource(fedSource(d)) // nothing more is heard from there
	}
	p, _, err := s.st.FedPeer(r.Context(), d)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, viewPeer(p))
}

func (s *Server) fedDeletePeer(w http.ResponseWriter, r *http.Request) {
	if s.fed == nil {
		herr.Write(w, s.fedOff())
		return
	}
	d := strings.ToLower(r.PathValue("domain"))
	if err := s.st.DeleteFedPeer(r.Context(), d); err != nil {
		herr.Write(w, err)
		return
	}
	s.fed.Forget(d)
	s.hub.Presence.DropSource(fedSource(d))
	w.WriteHeader(http.StatusNoContent)
}

// --- the server-to-server API (/v1/fed/, spec §12.4) ---

// bufWriter collects a response so it can be signed.
type bufWriter struct {
	h      http.Header
	status int
	buf    bytes.Buffer
	stream *fedStream // a file to send instead of buf (fedDownload)
}

func (b *bufWriter) Header() http.Header { return b.h }
func (b *bufWriter) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}
func (b *bufWriter) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = 200
	}
	return b.buf.Write(p)
}

// fedSigned runs h and signs its response for the requesting server.
func (s *Server) fedSigned(w http.ResponseWriter, r *http.Request, h func(w http.ResponseWriter)) {
	bw := &bufWriter{h: http.Header{}}
	h(bw)
	if bw.status == 0 {
		bw.status = 200
	}
	if st := bw.stream; st != nil {
		// A file: hash it from disk, sign the hash, then stream it.
		defer st.f.Close()
		hs := sha256.New()
		n, err := io.Copy(hs, st.f)
		if _, serr := st.f.Seek(0, io.SeekStart); err != nil || serr != nil {
			herr.Write(w, herr.New(herr.Internal, "couldn't read the file"))
			return
		}
		w.Header().Set("Content-Type", st.mime)
		w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
		w.Header().Set(fed.HdrSig, s.fed.Identity().SignResponseHash(r.Header.Get(fed.HdrSig), 200, hex.EncodeToString(hs.Sum(nil))))
		w.WriteHeader(200)
		io.Copy(w, st.f)
		return
	}
	for k, v := range bw.h {
		w.Header()[k] = v
	}
	w.Header().Set(fed.HdrSig, s.fed.Identity().SignResponse(r.Header.Get(fed.HdrSig), bw.status, bw.buf.Bytes()))
	w.WriteHeader(bw.status)
	w.Write(bw.buf.Bytes())
}

type fedHandler func(w http.ResponseWriter, r *http.Request, peer store.FedPeer, body []byte)

// fedBodyMax caps the body of every server-to-server request but file
// uploads (fedUpload streams those, up to HOMEWREN_UPLOAD_MAX).
const fedBodyMax = 1 << 20

// fedIn authenticates a server-to-server request: TLS always (even in test
// mode), then HFCP-Fed-From must name a usable peer and the signature be its
// (a paired peer's pinned key or an open peer's published one), all before
// the body is read (at most fedBodyMax). Older servers don't say what their
// body hashes to, so their signature is checked after. The read deadline is
// set in ServeHTTP.
func (s *Server) fedIn(h fedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.fedTransport(w, r) {
			return
		}
		s.fedSigned(w, r, func(w http.ResponseWriter) {
			if r.ContentLength > fedBodyMax { // whoever asks
				refuseUnread(w, &herr.Error{Code: herr.BadRequest, Message: "request too large", HTTP: http.StatusRequestEntityTooLarge})
				return
			}
			peer, sum, err := s.fed.Authenticate(r.Context(), r)
			if err != nil {
				refuseUnread(w, err)
				return
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, fedBodyMax+1))
			if err != nil {
				herr.Write(w, herr.BadRequestf("couldn't read the request"))
				return
			}
			if len(body) > fedBodyMax {
				refuseUnread(w, &herr.Error{Code: herr.BadRequest, Message: "request too large", HTTP: http.StatusRequestEntityTooLarge})
				return
			}
			if got := fedBodyHash(body); sum == "" {
				if peer, err = s.fed.VerifyHash(r.Context(), r, peer, got); err != nil {
					herr.Write(w, err)
					return
				}
			} else if got != sum {
				herr.Write(w, herr.BadRequestf("the request's body isn't the one that was signed"))
				return
			}
			h(w, r, peer, body)
		})
	}
}

// fedTransport: federation is on and the request came over TLS.
func (s *Server) fedTransport(w http.ResponseWriter, r *http.Request) bool {
	if s.fed == nil {
		herr.Write(w, herr.NotFoundf("federation is off on this server"))
		return false
	}
	if !s.secure(r) {
		herr.Write(w, herr.New(herr.TransportInsecure, "server-to-server requests must use TLS"))
		return false
	}
	return true
}

// refuseUnread answers err without reading the request body, and closes the
// connection after: otherwise net/http would first read (and discard) up to
// 256 KiB of it to keep the connection, at the sender's pace.
func refuseUnread(w http.ResponseWriter, err error) {
	w.Header().Set("Connection", "close")
	herr.Write(w, err)
}

func fedBodyHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// fedPair is POST /fed/pair: a server using one of our invites.
func (s *Server) fedPair(w http.ResponseWriter, r *http.Request) {
	if s.fed == nil {
		herr.Write(w, herr.NotFoundf("federation is off on this server"))
		return
	}
	if !s.secure(r) {
		herr.Write(w, herr.New(herr.TransportInsecure, "server-to-server requests must use TLS"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	if err != nil {
		herr.Write(w, herr.BadRequestf("request too large"))
		return
	}
	s.fedSigned(w, r, func(w http.ResponseWriter) {
		out, err := s.fed.AcceptPair(r.Context(), r, body)
		if err != nil {
			herr.Write(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	})
}

// fedUser is GET /fed/users/{username}: does this user exist, and their name.
func (s *Server) fedUser(w http.ResponseWriter, r *http.Request, peer store.FedPeer, _ []byte) {
	// Every answer takes at least fedUserFloor, so a missing account (no
	// rules to check) can't be told from a refusing one by its speed.
	defer func(start time.Time) {
		if d := fedUserFloor - time.Since(start); d > 0 {
			time.Sleep(d)
		}
	}(time.Now())
	// as is a plain HFCP address on the asking server: never xmpp: or any
	// other scheme, which would name a different person (spec §3.2).
	if strings.Contains(r.URL.Query().Get("as"), ":") {
		herr.Write(w, herr.BadRequestf("as is an address on the asking server, without a scheme"))
		return
	}
	u, ok, err := s.st.LocalFedUser(r.Context(), strings.ToLower(r.PathValue("username")))
	if err != nil {
		herr.Write(w, err)
		return
	}
	if ok {
		// Reach and contact rules (spec §6.10, §12.8): someone the asker
		// can't reach answers exactly like someone who doesn't exist. as
		// counts only when it is on the asking server.
		as := strings.ToLower(r.URL.Query().Get("as"))
		if _, dom, _ := strings.Cut(as, "@"); dom != peer.Domain {
			as = ""
		}
		d, err := s.st.DecideFor(r.Context(), u.ID, as, peer.Domain, peer.Trust == store.TrustPaired && peer.Status == "paired")
		if err != nil {
			herr.Write(w, err)
			return
		}
		ok = d != store.Refuse
	}
	if !ok {
		herr.Write(w, herr.NotFoundf("no such user"))
		return
	}
	writeJSON(w, 200, map[string]string{"addr": u.Addr + "@" + s.cfg.Domain, "display_name": u.DisplayName})
}

// fedUserFloor is the least time GET /fed/users takes to answer.
const fedUserFloor = 25 * time.Millisecond

// fedEvents is GET /fed/events?after=&timeout=: the feed of conversations
// hosted here, as the peer's users may see them (long-poll, like /v1/events).
func (s *Server) fedEvents(w http.ResponseWriter, r *http.Request, peer store.FedPeer, _ []byte) {
	after, err := intParam(r, "after", 0, 0, 1<<62)
	if err != nil {
		herr.Write(w, err)
		return
	}
	timeout, err := intParam(r, "timeout", 0, 0, 60)
	if err != nil {
		herr.Write(w, err)
		return
	}
	from := after
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for {
		wake := s.fed.WakeCh()
		// A position from before this server was restored from a backup (spec
		// §8). Each time round: the restore may happen while the peer waits.
		pos, cur, err := s.st.PositionOf(r.Context(), from)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if pos == store.PositionAhead {
			// Nobody told homewren about the restore, so message numbers may repeat:
			// say so on both sides instead of sending nothing, for ever.
			if _, told := s.fedAhead.LoadOrStore(peer.Domain, true); !told {
				log.Printf("ERROR: %s has events of this server up to %d, but the database ends at %d. It was restored from an older copy: stop homewren, run \"homewren new-history\" once and start it again. Until then %s gets no new messages.", peer.Domain, from, cur, peer.Domain)
			}
			herr.Write(w, herr.New(herr.EventsResync, fmt.Sprintf("this server's events end at %d, before your position %d: it was restored from a backup, and its admin has to run \"homewren new-history\"", cur, from)))
			return
		}
		restored := pos == store.PositionLost
		evs, next, err := s.st.FedEventsAfter(r.Context(), peer.Domain, after, 500)
		if err != nil {
			herr.Write(w, err)
			return
		}
		left := time.Until(deadline)
		if len(evs) > 0 || left <= 0 || restored {
			out := map[string]any{"next": next, "events": evs}
			if restored {
				out["restored"] = true
			}
			writeJSON(w, 200, out)
			return
		}
		after = next
		t := time.NewTimer(min(left, 2*time.Second))
		select {
		case <-r.Context().Done():
			t.Stop()
			return
		case <-wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// fedConv is GET /fed/conversations/{id}: a snapshot for a new replica.
func (s *Server) fedConv(w http.ResponseWriter, r *http.Request, peer store.FedPeer, _ []byte) {
	c, err := s.st.FedConversation(r.Context(), peer.Domain, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, c)
}

// fedSendReq is POST /fed/conversations/{id}/messages: a message from a
// user of the peer. txn is the idempotency id the peer derives from the
// sending device and its txn, so retries return the original.
type fedSendReq struct {
	As    string `json:"as"`
	Later bool   `json:"later,omitempty"` // sent by their server at a chosen time (spec §7.1)
	store.SendInput
}

type fedWriteResp struct {
	Message *store.Message `json:"message,omitempty"`
	Seq     int64          `json:"seq"`
	Call    *store.Call    `json:"call,omitempty"` // the call_ actions (fed_calls.go)
}

func (s *Server) fedSend(w http.ResponseWriter, r *http.Request, peer store.FedPeer, body []byte) {
	var req fedSendReq
	if err := json.Unmarshal(body, &req); err != nil {
		herr.Write(w, herr.BadRequestf("malformed JSON"))
		return
	}
	convID := r.PathValue("id")
	me, err := s.st.FedActor(r.Context(), peer.Domain, req.As, convID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	dev, err := s.st.FedDevice(r.Context(), me.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	req.SendInput.Later = req.Later
	req.Persist = nil // ephemeral messages don't cross servers in v0.1
	// Only a server's own bridges and bots set these (spec §10.4, §11.6),
	// and neither works in conversations hosted elsewhere.
	if req.Origin != nil || req.Actions != nil {
		herr.Write(w, herr.BadRequestf("origin and actions don't cross servers"))
		return
	}
	// A request holds at most store.MaxHeldMessages (spec §6.10).
	if full, err := s.st.RequestFull(r.Context(), convID); err != nil {
		herr.Write(w, err)
		return
	} else if full {
		herr.Write(w, herr.Forbiddenf("this conversation takes no more messages until someone answers"))
		return
	}
	m, created, seq, err := s.st.Send(r.Context(), me, dev, convID, &req.SendInput)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := 200
	if created {
		status = http.StatusCreated
		s.notify(r.Context(), convID)
		s.queueMsgPush(convID, m.ID, me.ID, m.N)
	}
	m.Txn = ""
	writeJSON(w, status, fedWriteResp{Message: m, Seq: seq})
}

// fedActionReq is POST /fed/conversations/{id}/actions: every other write
// by a user of the peer. id makes retries safe.
type fedActionReq struct {
	ID              string      `json:"id"`
	As              string      `json:"as"`
	Op              string      `json:"op"` // edit | delete | react | unreact | read | add_member | remove_member | update | call_…
	Message         string      `json:"message,omitempty"`
	Call            string      `json:"call,omitempty"`
	Kind            string      `json:"kind,omitempty"` // call_start
	Key             string      `json:"key,omitempty"`
	Body            *store.Body `json:"body,omitempty"`
	N               *int64      `json:"n,omitempty"`
	Addr            string      `json:"addr,omitempty"`
	Title           *string     `json:"title,omitempty"`
	Federation      *string     `json:"federation,omitempty"`
	History         *string     `json:"history,omitempty"`
	FederationPeers *string     `json:"federation_peers,omitempty"`
	// Args of the card ops (cards.go).
	Args json.RawMessage `json:"args,omitempty"`
}

func (s *Server) fedAction(w http.ResponseWriter, r *http.Request, peer store.FedPeer, body []byte) {
	var req fedActionReq
	if err := json.Unmarshal(body, &req); err != nil {
		herr.Write(w, herr.BadRequestf("malformed JSON"))
		return
	}
	if req.ID == "" || len(req.ID) > 128 {
		herr.Write(w, herr.BadRequestf("id is required (1-128 bytes)"))
		return
	}
	ctx := r.Context()
	if status, res, ok, err := s.st.FedWrite(ctx, peer.Domain, req.ID); err != nil {
		herr.Write(w, err)
		return
	} else if ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write(res)
		return
	}
	convID := r.PathValue("id")
	me, err := s.st.FedActor(ctx, peer.Domain, req.As, convID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	inConv := func() error {
		c, _, ok, err := s.st.MessageConv(ctx, req.Message)
		if err == nil && (!ok || c != convID) {
			err = herr.NotFoundf("no such message")
		}
		return err
	}
	var seq int64
	var extra []string
	var call *store.Call
	switch req.Op {
	case "call_start", "call_join", "call_decline", "call_leave", "call_end", "call_voicemail":
		call, seq, err = s.fedCallAction(ctx, me, convID, &req)
	case "edit":
		if err = inConv(); err == nil {
			_, seq, err = s.st.Edit(ctx, me, req.Message, req.Body)
		}
	case "delete":
		if err = inConv(); err == nil {
			_, seq, err = s.st.Delete(ctx, me, req.Message)
		}
	case "react", "unreact":
		if err = inConv(); err == nil {
			_, seq, err = s.st.React(ctx, me, req.Message, req.Key, req.Op == "react")
		}
	case "pin", "unpin":
		if err = inConv(); err == nil {
			_, seq, err = s.st.Pin(ctx, me, req.Message, req.Op == "pin")
		}
	case "read":
		if req.N == nil {
			err = herr.BadRequestf("n is required")
		} else {
			seq, err = s.st.MarkRead(ctx, me, convID, *req.N)
		}
	case "add_member":
		if err = s.fed.EnsureRemoteUserFor(ctx, peer.Domain, req.Addr, me.Addr); err == nil {
			_, seq, err = s.st.AddMember(ctx, me, convID, req.Addr)
		}
	case "remove_member":
		var removed string
		_, removed, seq, err = s.st.RemoveMember(ctx, me, convID, req.Addr)
		extra = append(extra, removed)
	case "update":
		_, seq, err = s.st.UpdateConversation(ctx, me, convID, store.ConvUpdate{Title: req.Title, Federation: req.Federation,
			History: req.History, FederationPeers: req.FederationPeers})
	default:
		if o, ok := cardOpNamed(req.Op); !ok {
			err = herr.BadRequestf("unknown op")
		} else if err = inConv(); err == nil {
			_, seq, err = o.run(ctx, s.st, me, req.Message, req.Args)
		}
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	if seq > 0 && call == nil { // calls told everyone themselves
		s.notify(ctx, convID, extra...)
	}
	res, _ := json.Marshal(fedWriteResp{Seq: seq, Call: call})
	if err := s.st.SaveFedWrite(ctx, peer.Domain, req.ID, 200, res); err != nil {
		log.Printf("federation: remembering write %s from %s: %v", req.ID, peer.Domain, err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(res)
}

// fedUpload is POST /fed/media: a file a peer's user is about to send in a
// conversation hosted here (raw bytes; HFCP-Fed-As names the user).
func (s *Server) fedUpload(w http.ResponseWriter, r *http.Request) {
	if !s.fedTransport(w, r) {
		return
	}
	// Errors are signed like every federation answer; the file streams to
	// disk (never whole in memory). Who sends it is known before a byte of it
	// is read, except from an older server (Authenticate): then it is checked
	// after, and nothing is said before.
	s.fedSigned(w, r, func(w http.ResponseWriter) {
		if r.ContentLength > s.cfg.UploadMax { // whoever asks
			refuseUnread(w, herr.New(herr.UploadSize, "file too large"))
			return
		}
		peer, sum, err := s.fed.Authenticate(r.Context(), r)
		if err != nil {
			refuseUnread(w, err)
			return
		}
		sender := func() (string, error) {
			as := strings.ToLower(r.Header.Get(fed.HdrAs))
			if !ids.ValidLocalpart(as) {
				return "", herr.BadRequestf("HFCP-Fed-As is required")
			}
			u, ok, err := s.st.RemoteUser(r.Context(), as+"@"+peer.Domain)
			if err == nil && !ok {
				err = herr.Forbiddenf("that user shares no conversation with this server")
			}
			return u.ID, err
		}
		var uid string
		if sum != "" {
			if uid, err = sender(); err == nil {
				err = s.checkQuota(r.Context(), uid, r.ContentLength)
			}
			if err != nil {
				refuseUnread(w, err)
				return
			}
		} else {
			done, ok := s.unproven.take(limit.IPKey(s.clientIP(r)))
			if !ok {
				refuseUnread(w, fed.Unavailable("too many uploads at once, try again shortly"))
				return
			}
			defer done()
		}
		info, err := s.disk.Save(r.Body, r.Header.Get("Content-Type"), s.cfg.UploadMax)
		switch {
		case errors.Is(err, media.ErrEmpty):
			herr.Write(w, herr.BadRequestf("empty upload"))
			return
		case errors.Is(err, media.ErrTooLarge):
			herr.Write(w, herr.New(herr.UploadSize, "file too large"))
			return
		case err != nil:
			herr.Write(w, err)
			return
		}
		if got := strings.TrimPrefix(info.ID, "sha256:"); sum == "" {
			if peer, err = s.fed.VerifyHash(r.Context(), r, peer, got); err == nil {
				uid, err = sender()
			}
		} else if got != sum {
			err = herr.BadRequestf("the file isn't the one that was signed")
		}
		if err == nil {
			err = s.checkQuota(r.Context(), uid, info.Size, info.ID)
		}
		if err != nil {
			s.dropUnrecorded(r.Context(), info.ID)
			herr.Write(w, err)
			return
		}
		defer s.disk.Keep(info.ID)
		if err := s.st.RecordUpload(r.Context(), uid, info); err != nil {
			herr.Write(w, err)
			return
		}
		writeJSON(w, 200, info)
	})
}

// unproven counts uploads from servers whose signature can be checked only
// after the file is here: at most two from one address and sixteen in all.
type unproven struct {
	mu sync.Mutex
	n  int
	by map[string]int
}

func (u *unproven) take(place string) (done func(), ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.n >= 16 || u.by[place] >= 2 {
		return nil, false
	}
	if u.by == nil {
		u.by = map[string]int{}
	}
	u.n++
	u.by[place]++
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.n--
		if u.by[place]--; u.by[place] == 0 {
			delete(u.by, place)
		}
	}, true
}

// fedDownload is GET /fed/media/{id}: a file on a message the peer's users
// can see (or one they uploaded). It streams from disk: the response
// signature covers the file's sha256, which is its id, checked first.
func (s *Server) fedDownload(w http.ResponseWriter, r *http.Request, peer store.FedPeer, _ []byte) {
	id := r.PathValue("id")
	if !ids.ValidFile(id) {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	ok, err := s.st.FedCanReadFile(r.Context(), peer.Domain, id)
	if err != nil {
		herr.Write(w, err)
		return
	}
	info, have, err := s.st.FileInfo(r.Context(), id)
	if err != nil {
		herr.Write(w, err)
		return
	}
	var f *os.File
	if ok && have {
		f, err = os.Open(s.disk.Path(id))
	}
	if f == nil || err != nil {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	streamed := &fedStream{f: f, mime: info.Mime}
	w.(*bufWriter).stream = streamed
}

// fedStream is a file fedSigned sends after its signed header instead of a
// buffered body.
type fedStream struct {
	f    *os.File
	mime string
}

// --- forwarding client writes in conversations hosted elsewhere ---

// fedRoute wraps authenticated client handlers. Writes in a replica (a
// conversation hosted on another server) go to the host; requests that name
// people on other servers first make sure those people have local rows.
func (s *Server) fedRoute(local http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var host *string
		var convID string
		switch r.Pattern {
		case "POST /v1/conversations":
			if s.fed != nil && !s.ensureRemoteBody(w, r, func(b []byte) []string {
				var req createConvReq
				json.Unmarshal(b, &req)
				return req.Members
			}) {
				return
			}
		case "POST /v1/conversations/{id}/messages", "PATCH /v1/conversations/{id}", "POST /v1/conversations/{id}/members",
			"DELETE /v1/conversations/{id}/members/{addr}", "POST /v1/conversations/{id}/read", "POST /v1/conversations/{id}/call":
			convID = r.PathValue("id")
			h, _, err := s.st.ConvHost(ctx, convID)
			if err != nil {
				herr.Write(w, err)
				return
			}
			host = h
			if host == nil && r.Pattern == "POST /v1/conversations/{id}/members" && s.fed != nil {
				if !s.ensureRemoteBody(w, r, func(b []byte) []string {
					var req addrReq
					json.Unmarshal(b, &req)
					return []string{req.Addr}
				}) {
					return
				}
			}
		case "PATCH /v1/messages/{id}", "DELETE /v1/messages/{id}", "PUT /v1/messages/{id}/reactions/{key}", "DELETE /v1/messages/{id}/reactions/{key}",
			"PUT /v1/messages/{id}/pin", "DELETE /v1/messages/{id}/pin":
			c, h, _, err := s.st.MessageConv(ctx, r.PathValue("id"))
			if err != nil {
				herr.Write(w, err)
				return
			}
			convID, host = c, h
		case "POST /v1/calls/{id}/join", "POST /v1/calls/{id}/decline", "POST /v1/calls/{id}/leave", "POST /v1/calls/{id}/end", "POST /v1/calls/{id}/recording":
			// An unknown call is the handler's to answer.
			if c, h, err := s.st.CallHost(ctx, r.PathValue("id")); err == nil {
				convID, host = c, h
			} else if herr.As(err) == nil {
				herr.Write(w, err)
				return
			}
		default:
			if _, ok := cardOpOf(r.Pattern); ok {
				c, h, _, err := s.st.MessageConv(ctx, r.PathValue("id"))
				if err != nil {
					herr.Write(w, err)
					return
				}
				convID, host = c, h
			}
		}
		if host == nil {
			local(w, r)
			return
		}
		s.forward(w, r, local, *host, convID)
	}
}

// fedAccepted: someone accepted a conversation; if another server hosts it,
// the files of its messages so far come now (spec §12.7).
func (s *Server) fedAccepted(c *store.Conversation) {
	if s.fed != nil && c != nil && c.Host != nil {
		s.fed.FetchHeld(*c.Host, c.ID)
	}
}

// fedRevealed is fedAccepted for a conversation a child may see now: a
// guardian said yes, or nobody unapproved is in it any more (spec §6.13).
func (s *Server) fedRevealed(convID string) {
	if s.fed == nil || !s.st.HasChildren() {
		return
	}
	if host, ok, err := s.st.ConvHost(context.Background(), convID); err == nil && ok && host != nil {
		s.fed.FetchHeld(*host, convID)
	}
}

// ensureRemoteBody reads the body, makes sure every remote address in it
// has a local row (asking the person's server), and restores the body.
func (s *Server) ensureRemoteBody(w http.ResponseWriter, r *http.Request, addrs func([]byte) []string) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		herr.Write(w, herr.BadRequestf("request too large"))
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	as := s.qualify(principal(r).User.Addr)
	for _, a := range addrs(b) {
		// A child's server asks nobody about someone the guardians haven't
		// approved (spec §6.13).
		if err := s.st.ChildMayContact(r.Context(), principal(r).User.ID, a); err != nil {
			herr.Write(w, err)
			return false
		}
		if _, _, err := s.fed.EnsureRemoteUser(r.Context(), a, as); err != nil {
			herr.Write(w, err)
			return false
		}
	}
	return true
}

// qualify turns a bare address into this server's qualified one, for the host.
func (s *Server) qualify(addr string) string {
	a := strings.ToLower(strings.TrimSpace(addr))
	if !strings.Contains(a, "@") {
		return a + "@" + s.cfg.Domain
	}
	return a
}

func writeID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// forward sends a client's write in a replica to its host, waits until the
// host's feed has brought the result here, and answers like the local handler.
func (s *Server) forward(w http.ResponseWriter, r *http.Request, local http.HandlerFunc, host, convID string) {
	ctx := r.Context()
	p := principal(r)
	if r.Pattern == "POST /v1/conversations/{id}/call" || strings.HasPrefix(r.Pattern, "POST /v1/calls/") {
		s.forwardCall(w, r, host, convID)
		return
	}
	if s.fed == nil {
		herr.Write(w, &herr.Error{Code: store.CodeFedUnavailable, HTTP: 503, Message: "this conversation is hosted on " + host + ", and federation is off on this server"})
		return
	}
	// Members only, as locally (a replica holds the same membership).
	if _, err := s.st.GetConversation(ctx, p.User.ID, convID); err != nil {
		herr.Write(w, err)
		return
	}
	_, card := cardOpOf(r.Pattern)
	switch { // a child's quiet hours are this server's to keep (spec §6.13)
	case card, slices.Contains([]string{"POST /v1/conversations/{id}/messages", "PATCH /v1/messages/{id}",
		"PUT /v1/messages/{id}/reactions/{key}", "PUT /v1/messages/{id}/pin"}, r.Pattern):
		if err := s.st.CheckQuiet(ctx, p.User.ID, convID); err != nil {
			herr.Write(w, err)
			return
		}
	}
	if r.Pattern == "POST /v1/conversations/{id}/messages" {
		s.forwardSend(w, r, local, host, convID)
		return
	}
	req := fedActionReq{ID: writeID(), As: p.User.Addr, Message: r.PathValue("id")}
	answer := "" // the op whose answer this write gets, when not its own
	switch r.Pattern {
	case "PATCH /v1/messages/{id}":
		var e editReq
		if err := readJSON(w, r, &e); err != nil {
			herr.Write(w, err)
			return
		}
		req.Op, req.Body = "edit", e.Body
	case "DELETE /v1/messages/{id}":
		req.Op = "delete"
	case "PUT /v1/messages/{id}/reactions/{key}":
		req.Op, req.Key = "react", r.PathValue("key")
	case "DELETE /v1/messages/{id}/reactions/{key}":
		req.Op, req.Key = "unreact", r.PathValue("key")
	case "PUT /v1/messages/{id}/pin":
		req.Op = "pin"
	case "DELETE /v1/messages/{id}/pin":
		req.Op = "unpin"
	case "POST /v1/conversations/{id}/read":
		var rr readReq
		if err := readJSON(w, r, &rr); err != nil {
			herr.Write(w, err)
			return
		}
		if rr.N == nil {
			herr.Write(w, herr.BadRequestf("n is required"))
			return
		}
		req.Op, req.N, req.Message = "read", rr.N, ""
	case "POST /v1/conversations/{id}/members":
		var ar addrReq
		if err := readJSON(w, r, &ar); err != nil {
			herr.Write(w, err)
			return
		}
		if err := s.st.ChildMayContact(ctx, p.User.ID, ar.Addr); err != nil {
			herr.Write(w, err)
			return
		}
		if err := s.st.CheckNew(ctx, p.User.ID, ar.Addr); err != nil { // spec §6.15
			herr.Write(w, err)
			return
		}
		req.Op, req.Addr, req.Message = "add_member", s.qualify(ar.Addr), ""
	case "DELETE /v1/conversations/{id}/members/{addr}":
		req.Op, req.Addr, req.Message = "remove_member", s.qualify(r.PathValue("addr")), ""
	case "PATCH /v1/conversations/{id}":
		var up store.ConvUpdate
		if err := readJSON(w, r, &up); err != nil {
			herr.Write(w, err)
			return
		}
		req.Op, req.Message = "update", ""
		req.Title, req.Federation, req.History, req.FederationPeers = up.Title, up.Federation, up.History, up.FederationPeers
	default:
		if o, ok := cardOpOf(r.Pattern); ok {
			req.Op, answer = o.op, "edit"
			if err := readJSON(w, r, &req.Args); err != nil {
				herr.Write(w, err)
				return
			}
		}
	}
	if answer == "" {
		answer = req.Op
	}
	if req.Op == "edit" {
		if err := s.st.CheckFedEdit(ctx, p.User, req.Message, req.Body); err != nil {
			herr.Write(w, err)
			return
		}
		// One edit of a message at a time, so the last one the host took is
		// also the last one kept here.
		l := &s.fedEdits[crc32.ChecksumIEEE([]byte(req.Message))%uint32(len(s.fedEdits))]
		l.Lock()
		defer l.Unlock()
		s.st.ExpectFedEdit(req.Message, req.Body)
	}
	body, _ := json.Marshal(req)
	res, err := s.fed.Forward(ctx, host, "POST", "/fed/conversations/"+convID+"/actions", body, nil)
	if err == nil {
		if err = res.Err(); err != nil && req.Op == "edit" {
			s.st.DropFedEdit(req.Message)
		}
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	var out fedWriteResp
	json.Unmarshal(res.Body, &out)
	if req.Op == "edit" {
		applied, err := s.st.ClaimFedEdit(ctx, host, convID, p.User, req.Message, req.Body)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if applied.Changed && s.fed.OnApplied != nil {
			s.fed.OnApplied(applied)
		}
	}
	if err := s.fed.CatchUp(ctx, host, out.Seq); err != nil {
		log.Printf("federation: catching up with %s: %v", host, err)
	}
	switch answer {
	case "edit", "delete":
		m, err := s.st.Message(ctx, p.User.ID, req.Message)
		if err != nil {
			herr.Write(w, err)
			return
		}
		writeJSON(w, 200, m)
	case "update", "add_member":
		c, err := s.st.GetConversation(ctx, p.User.ID, convID)
		if err != nil {
			herr.Write(w, err)
			return
		}
		writeJSON(w, 200, c)
	case "remove_member":
		if req.Addr == s.qualify(p.User.Addr) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		c, err := s.st.GetConversation(ctx, p.User.ID, convID)
		if err != nil {
			herr.Write(w, err)
			return
		}
		writeJSON(w, 200, c)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// fedTxn is the idempotency id a send carries to the host: derived from the
// sending device and its txn, so a retry (even after a restart) is the same
// write.
func fedTxn(deviceID, txn string) string {
	h := sha256.Sum256([]byte(deviceID + "\n" + txn))
	return "f" + hex.EncodeToString(h[:20])
}

func (s *Server) forwardSend(w http.ResponseWriter, r *http.Request, local http.HandlerFunc, host, convID string) {
	ctx := r.Context()
	p := principal(r)
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		herr.Write(w, herr.BadRequestf("request too large"))
		return
	}
	var in store.SendInput
	if err := json.Unmarshal(raw, &in); err != nil {
		herr.Write(w, herr.BadRequestf("malformed JSON: "+err.Error()))
		return
	}
	if !in.Persistent() { // ephemeral: reaches only this server's members in v0.1
		r.Body = io.NopCloser(bytes.NewReader(raw))
		local(w, r)
		return
	}
	err = in.Validate()
	if err == nil {
		err = agentFields(p, &in)
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	m, created, err := s.sendToHost(ctx, p.User, p.DeviceID, host, convID, &in)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, m)
}

// sendToHost sends a message in a conversation hosted elsewhere, and returns
// it once the host has numbered it. created is false for a retry.
func (s *Server) sendToHost(ctx context.Context, me store.User, deviceID, host, convID string, in *store.SendInput) (*store.Message, bool, error) {
	if m, err := s.st.ReplaySend(ctx, me, deviceID, convID, in); err != nil || m != nil {
		return m, false, err
	}
	if err := s.st.CheckSend(ctx, me.ID, convID, in); err != nil { // spec §6.15
		return nil, false, err
	}
	for _, f := range in.Files {
		ok, err := s.st.CanReadFile(ctx, me.ID, f.ID)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, herr.BadRequestf("unknown file " + f.ID)
		}
		if err := s.fed.PushFile(ctx, host, me.Addr, f.ID); err != nil {
			return nil, false, err
		}
	}
	fwd := fedSendReq{As: me.Addr, Later: in.Later, SendInput: *in}
	fwd.Txn = fedTxn(deviceID, in.Txn)
	body, _ := json.Marshal(fwd)
	res, err := s.fed.Forward(ctx, host, "POST", "/fed/conversations/"+convID+"/messages", body, nil)
	if err == nil {
		err = res.Err()
	}
	if err != nil {
		return nil, false, err
	}
	var out fedWriteResp
	if err := json.Unmarshal(res.Body, &out); err != nil || out.Message == nil || out.Message.Conv != convID {
		return nil, false, fed.Unavailable(host + " gave a bad answer")
	}
	s.st.ExpectFedEcho(out.Message.ID, me, in) // the feed brings it back as theirs (spec §12.6)
	if err := s.fed.CatchUp(ctx, host, out.Seq); err != nil {
		log.Printf("federation: catching up with %s: %v", host, err)
	}
	applied, err := s.st.ClaimFedSend(ctx, host, out.Message, me, deviceID, in)
	if err != nil {
		return nil, false, err
	}
	if applied.Changed && s.fed.OnApplied != nil {
		s.fed.OnApplied(applied)
	}
	m, err := s.st.Message(ctx, me.ID, out.Message.ID)
	return m, true, err
}
