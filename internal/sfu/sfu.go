// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sfu is the Calls profile's media server, inside homewren (spec §6.9):
// a selective forwarding unit on Pion WebRTC. Every participant has one
// PeerConnection to homewren, publishes its microphone, camera and screen on it,
// and receives everyone else's tracks on it. Media never goes device to
// device, and there is no STUN or TURN: homewren is ICE-lite and offers only
// its own host candidates, all on one UDP port (and optionally one TCP
// port) shared by every call.
//
// homewren is the trusted end, as it is for messages: DTLS-SRTP terminates here.
// Signalling travels over the HFCP WebSocket (internal/api); this package
// sees only opaque Signal sinks.
package sfu

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

// Config is the SFU's network and limits.
type Config struct {
	UDP string   // UDP listen address for all media, e.g. ":7882"
	TCP string   // ICE-TCP listen address, e.g. ":7881"; "" = off
	IPs []string // addresses announced to clients (LAN, WireGuard, public); empty = this machine's interface addresses
	// Local lists the server's own LAN and VPN addresses (local access, spec
	// §4.1), always announced beside IPs. Asked again for every call.
	Local func() []net.IP

	MaxPerCall  int // sessions in one call (default 12)
	MaxSessions int // sessions on the server (default 64)
	MaxPerUser  int // sessions of one user across calls (default 4)

	// Hard caps on what one published track may send, in bits per second;
	// packets beyond them are dropped before fan-out. Zero means the default.
	AudioCap, CameraCap, ScreenCap int
	// What the server asks publishers' encoders to stay under (REMB), per source.
	AudioTarget, CameraTarget, ScreenTarget int
}

func (c *Config) defaults() {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&c.MaxPerCall, 12)
	def(&c.MaxSessions, 64)
	def(&c.MaxPerUser, 4)
	def(&c.AudioCap, 200_000)
	def(&c.CameraCap, 2_500_000)
	def(&c.ScreenCap, 4_000_000)
	def(&c.AudioTarget, 64_000)
	def(&c.CameraTarget, 1_500_000)
	def(&c.ScreenTarget, 2_500_000)
}

// Who a session belongs to: the device (one session per device per call),
// its user, and the user's address in the call's conversation (spec §3.2).
type Who struct {
	Device string `json:"device"`
	User   string `json:"user"`
	Addr   string `json:"addr"`

	// A call through a bridge (spec §10.11) carries one audio codec, the
	// bridge's, unchanged. Bridged is set for everyone in such a call,
	// Carrier for the bridge's own session, and Codec (one of Codecs) is
	// the codec the carrier asks for, "" to leave it as it is.
	Bridged bool   `json:"-"`
	Carrier bool   `json:"-"`
	Codec   string `json:"-"`

	// Notices: this device tells its person when the call is recorded, and
	// says so (spec §6.9, "Recording").
	Notices bool `json:"-"`

	// Small: this device can send a small copy of its camera beside it when
	// asked (call.small), for people on weak links.
	Small bool `json:"-"`

	// Peer is the server a person in a call between servers is on, "" for
	// this one. Their Device is their row's device here, "#" and a number:
	// they may be in the call from several (spec §12.11).
	Peer string `json:"-"`
}

// Codecs a call through a bridge can use, by the name bridges give them.
var Codecs = map[string]webrtc.RTPCodecParameters{
	"opus": opusCodec,
	"G722": {RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeG722, ClockRate: 8000}, PayloadType: 9},
	"PCMU": {RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}, PayloadType: 0},
	"PCMA": {RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000}, PayloadType: 8},
}

// defaultCodec is what a bridge's call uses until the bridge says.
const defaultCodec = "PCMU"

var opusCodec = webrtc.RTPCodecParameters{
	RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2,
		SDPFmtpLine: "minptime=10;useinbandfec=1;usedtx=1"},
	PayloadType: 111,
}

// redCodec carries each piece of sound again in the packets after it (RFC
// 2198), for links that lose packets.
var redCodec = webrtc.RTPCodecParameters{
	RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: "audio/red", ClockRate: 48000, Channels: 2, SDPFmtpLine: "111/111"},
	PayloadType:        63,
}

var vp8Codec = webrtc.RTPCodecParameters{
	RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000,
		RTCPFeedback: []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}}},
	PayloadType: 96,
}

// rtxCodec resends lost pictures on a stream of their own (RFC 4588).
var rtxCodec = webrtc.RTPCodecParameters{
	RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeRTX, ClockRate: 90000, SDPFmtpLine: "apt=96"},
	PayloadType:        97,
}

// Signal is where a session's frames go: the WebSocket that joined it.
// Send must not block; it reports false when the frame couldn't be queued.
type Signal interface {
	Send(frame []byte) bool
}

// Errors the API maps to HFCP error codes.
var (
	ErrNoSession = errors.New("no such call session")
	ErrLimit     = errors.New("call limit reached")
	ErrBadSID    = errors.New("sid must be 8 to 64 characters of [A-Za-z0-9_-]")
	ErrClosed    = errors.New("media server closed")
)

// Reasons a session closes (call.closed).
const (
	ReasonLeft     = "left"
	ReasonEnded    = "ended"
	ReasonReplaced = "replaced"
	ReasonRemoved  = "removed"
	ReasonFailed   = "failed"
	ReasonLimit    = "limit"
)

// SFU is the media server: one per homewren.
type SFU struct {
	cfg    Config
	udp    net.PacketConn
	tcp    net.Listener
	udpMux ice.UDPMux
	tcpMux ice.TCPMux
	v4only bool

	apiMu      sync.Mutex // the engine and the addresses it announces (engine)
	api        *engine
	ips        []net.IP
	bridged    *engine  // for calls through a bridge: the phone codecs too
	linked     *engine  // for media links to other servers (link.go)
	apps       *engine  // for XMPP apps (app.go)
	candidates []string // "udp 192.168.1.10:7882", for the log and discovery

	// onPresence is called (on its own goroutine) when the set of connected
	// devices in a call changes.
	presenceMu sync.Mutex
	onPresence func(callID string)
	onRecEnd   func(callID, id, reason, who string)
	onRecHeard func(callID, id string, users []string)

	mu     sync.Mutex
	rooms  map[string]*room
	closed bool
}

// New opens the media ports and prepares the WebRTC engine. presence is
// called with a call id whenever who is connected to it changes.
func New(cfg Config, presence func(callID string)) (*SFU, error) {
	cfg.defaults()
	s := &SFU{cfg: cfg, rooms: map[string]*room{}, onPresence: presence}

	ips, err := cfg.mediaIPs()
	if err != nil {
		return nil, err
	}
	network := "udp4"
	for _, ip := range ips {
		if ip.To4() == nil {
			network = "udp"
		}
	}
	udpAddr, err := net.ResolveUDPAddr(network, cfg.UDP)
	if err != nil {
		return nil, fmt.Errorf("media UDP address %q: %w", cfg.UDP, err)
	}
	uc, err := net.ListenUDP(network, udpAddr)
	if err != nil {
		return nil, fmt.Errorf("media UDP %s: %w", cfg.UDP, err)
	}
	_ = uc.SetReadBuffer(4 << 20) // best effort
	_ = uc.SetWriteBuffer(4 << 20)
	s.udp = uc

	if cfg.TCP != "" {
		tl, err := net.Listen(strings.Replace(network, "udp", "tcp", 1), cfg.TCP)
		if err != nil {
			uc.Close()
			return nil, fmt.Errorf("media TCP %s: %w", cfg.TCP, err)
		}
		s.tcp = tl
		s.tcpMux = webrtc.NewICETCPMux(nil, tl, 32)
	}
	s.udpMux = webrtc.NewICEUDPMux(nil, &stunConn{UDPConn: uc})
	s.v4only = network == "udp4"
	if err := s.build(ips); err != nil {
		s.closePorts()
		return nil, err
	}
	return s, nil
}

// engine is the WebRTC engine announcing the addresses this machine has
// now: a server that started before its network was up, or moved to another
// one, offers the right ones to the next call.
func (s *SFU) engine(bridged bool) *engine {
	ips, err := s.cfg.mediaIPs()
	s.apiMu.Lock()
	defer s.apiMu.Unlock()
	if err == nil && !slices.EqualFunc(s.usable(ips), s.ips, net.IP.Equal) {
		if err := s.build(ips); err != nil {
			log.Printf("calls: keeping the media addresses: %v", err)
		} else {
			log.Printf("calls: media now at %s", strings.Join(s.candidates, ", "))
		}
	}
	if bridged {
		return s.bridged
	}
	return s.api
}

// usable drops IPv6 addresses when the media sockets are IPv4 only.
func (s *SFU) usable(ips []net.IP) []net.IP {
	if !s.v4only {
		return ips
	}
	return slices.DeleteFunc(slices.Clone(ips), func(ip net.IP) bool { return ip.To4() == nil })
}

// build makes the engine for a set of addresses, on the open media ports.
func (s *SFU) build(all []net.IP) error {
	ips := s.usable(all)
	port := s.UDPPort()
	var candidates []string
	se := webrtc.SettingEngine{}
	se.SetLite(true)
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled) // no mDNS on the LAN either (0 would be the default, on)
	se.SetICETimeouts(8*time.Second, 20*time.Second, 2*time.Second)
	se.SetIncludeLoopbackCandidate(true) // only what announceIPs chose is ever offered
	se.DisableActiveTCP(true)
	_ = se.SetAnsweringDTLSRole(webrtc.DTLSRoleServer) // we always offer; this only matters if a client ever does
	se.SetSRTPProtectionProfiles(0x0007, 0x0001)       // SRTP_AEAD_AES_128_GCM, SRTP_AES128_CM_HMAC_SHA1_80
	se.SetICEUDPMux(&fixedMux{UDPMux: s.udpMux, addrs: udpAddrs(ips, port)})
	nets := []webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6}
	for _, ip := range ips {
		candidates = append(candidates, "udp "+net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	}
	if s.tcp != nil {
		se.SetICETCPMux(s.tcpMux)
		nets = append(nets, webrtc.NetworkTypeTCP4, webrtc.NetworkTypeTCP6)
		tport := s.TCPPort()
		for _, ip := range ips {
			candidates = append(candidates, "tcp "+net.JoinHostPort(ip.String(), strconv.Itoa(tport)))
		}
		// ICE-TCP gathers from the interfaces; announce the configured addresses instead.
		strs := make([]string, len(ips))
		for i, ip := range ips {
			strs[i] = ip.String()
		}
		if err := se.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			External: strs, AsCandidateType: webrtc.ICECandidateTypeHost, Mode: webrtc.ICEAddressRewriteReplace,
			Networks: []webrtc.NetworkType{webrtc.NetworkTypeTCP4, webrtc.NetworkTypeTCP6},
		}); err != nil {
			return err
		}
	}
	se.SetNetworkTypes(nets)

	linked, err := s.linkAPI(ips, port)
	if err != nil {
		return err
	}
	apps, err := s.appAPI(ips, port)
	if err != nil {
		return err
	}
	api, err := newAPI(se, forBrowsers)
	if err != nil {
		return err
	}
	bridged, err := newAPI(se, forBridges)
	if err != nil {
		return err
	}
	s.api, s.bridged, s.linked, s.apps = api, bridged, linked, apps
	s.ips, s.candidates = ips, candidates
	return nil
}

// Who an engine is for: calls through a bridge add the phone's codecs, which
// ordinary calls never offer; XMPP apps get none of what helps bad links but
// isn't in their calls.
type engineFor int

const (
	forBrowsers engineFor = iota
	forBridges
	forLinks
	forApps
)

// newAPI is a WebRTC engine on the shared ports.
func newAPI(se webrtc.SettingEngine, who engineFor, exts ...string) (*engine, error) {
	m := &webrtc.MediaEngine{}
	if err := registerCodecs(m, who); err != nil {
		return nil, err
	}
	for _, uri := range exts {
		for _, typ := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo} {
			if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: uri}, typ); err != nil {
				return nil, err
			}
		}
	}
	if who == forBridges {
		for _, name := range []string{"G722", "PCMU", "PCMA"} {
			if err := m.RegisterCodec(Codecs[name], webrtc.RTPCodecTypeAudio); err != nil {
				return nil, err
			}
		}
	}
	ir := &interceptor.Registry{}
	down := &downlinks{}
	ir.Add(down) // first: closest to the wire
	// Answer subscribers' NACKs from a cache of what we sent them. What the
	// uplink lost is asked for in repair.go.
	m.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack"}, webrtc.RTPCodecTypeVideo)
	m.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack", Parameter: "pli"}, webrtc.RTPCodecTypeVideo)
	resend, err := nack.NewResponderInterceptor(nack.ResponderSize(1024))
	if err != nil {
		return nil, err
	}
	ir.Add(resend)
	if err := webrtc.ConfigureRTCPReports(ir); err != nil {
		return nil, err
	}
	// Transport-wide congestion control feedback, so each publisher's
	// encoder adapts to its own link to the server.
	if err := webrtc.ConfigureTWCCSender(m, ir); err != nil {
		return nil, err
	}
	return &engine{webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)), down}, nil
}

// registerCodecs: Opus and VP8 only, which every browser and libwebrtc
// build supports, so every publisher's packets fit every subscriber.
func registerCodecs(m *webrtc.MediaEngine, who engineFor) error {
	if err := m.RegisterCodec(opusCodec, webrtc.RTPCodecTypeAudio); err != nil {
		return err
	}
	if who == forBrowsers || who == forLinks {
		if err := m.RegisterCodec(redCodec, webrtc.RTPCodecTypeAudio); err != nil {
			return err
		}
	}
	if err := m.RegisterCodec(vp8Codec, webrtc.RTPCodecTypeVideo); err != nil {
		return err
	}
	if who != forApps {
		if err := m.RegisterCodec(rtxCodec, webrtc.RTPCodecTypeVideo); err != nil {
			return err
		}
	}
	// Audio levels (RFC 6464) from publishers, for the active speaker.
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		return err
	}
	for _, typ := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo} {
		if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.SDESMidURI}, typ); err != nil {
			return err
		}
	}
	return nil
}

// SetPresence replaces the presence callback.
func (s *SFU) SetPresence(fn func(callID string)) {
	s.presenceMu.Lock()
	s.onPresence = fn
	s.presenceMu.Unlock()
}

func (s *SFU) presence(callID string) {
	s.presenceMu.Lock()
	fn := s.onPresence
	s.presenceMu.Unlock()
	if fn != nil {
		fn(callID)
	}
}

// Candidates lists the transport addresses clients are offered.
func (s *SFU) Candidates() []string {
	s.apiMu.Lock()
	defer s.apiMu.Unlock()
	return s.candidates
}

// UDPPort and TCPPort are the media ports (0: off).
func (s *SFU) UDPPort() int { return s.udp.LocalAddr().(*net.UDPAddr).Port }
func (s *SFU) TCPPort() int {
	if s.tcp == nil {
		return 0
	}
	return s.tcp.Addr().(*net.TCPAddr).Port
}

func (s *SFU) closePorts() {
	if s.udp != nil {
		s.udp.Close()
	}
	if s.tcp != nil {
		s.tcp.Close()
	}
}

// Close ends every session and closes the ports.
func (s *SFU) Close() {
	s.mu.Lock()
	s.closed = true
	rooms := make([]*room, 0, len(s.rooms))
	for _, r := range s.rooms {
		rooms = append(rooms, r)
	}
	s.mu.Unlock()
	for _, r := range rooms {
		r.closeAll(ReasonFailed)
	}
	s.closePorts()
}

// ValidSID: a client-chosen media session id.
func ValidSID(sid string) bool {
	if len(sid) < 8 || len(sid) > 64 {
		return false
	}
	for _, c := range sid {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Join starts (or re-attaches) this device's media session in a call. The
// caller has checked that who may be in it. The answer comes as a
// call.offer frame on sig.
func (s *SFU) Join(callID string, who Who, sid string, sig Signal) error {
	if !ValidSID(sid) {
		return ErrBadSID
	}
	if old, _ := s.session(callID, who.Device, ""); old != nil {
		if old.sid == sid {
			old.attach(sig) // the same session from a new socket (a reconnect)
			if who.Codec != "" {
				old.room.useCodec(who.Codec)
			}
			return nil
		}
		old.close(ReasonReplaced) // one session per device: the newer one wins
	}
	p, err := newParticipant(s, who, sid, sig)
	if err != nil {
		return err
	}
	if err := s.place(callID, p); err != nil {
		p.discard()
		return err
	}
	if who.Bridged {
		p.preferCodec(p.room.useCodec(who.Codec))
	}
	p.room.added(p)
	p.start()
	return nil
}

// place puts a new session in its call's room, within the limits.
func (s *SFU) place(callID string, p *participant) error {
	who := p.who
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	// Limits: count sessions, not counting one of this device's that's going.
	total, mine, inCall := 0, 0, 0
	for id, rr := range s.rooms {
		for _, o := range rr.list() {
			if id == callID && o.who.Device == who.Device {
				continue
			}
			total++
			if o.who.User == who.User {
				mine++
			}
			if id == callID {
				inCall++
			}
		}
	}
	if total >= s.cfg.MaxSessions || mine >= s.cfg.MaxPerUser || inCall >= s.cfg.MaxPerCall {
		s.mu.Unlock()
		return ErrLimit
	}
	r := s.rooms[callID]
	if r != nil {
		r.mu.Lock()
		if r.stopped {
			r.mu.Unlock()
			r = nil // emptied a moment ago: start afresh
		} else {
			// Claim the spot now, so the room can't empty out under us.
			if prev := r.people[who.Device]; prev != nil {
				r.mu.Unlock()
				s.mu.Unlock()
				return ErrLimit // a concurrent join from the same device won
			}
			r.people[who.Device] = p
			r.gateLocked() // closed until they confirm a recording in progress
			r.mu.Unlock()
		}
	}
	if r == nil {
		r = newRoom(s, callID)
		r.people[who.Device] = p
		s.rooms[callID] = r
	}
	p.room = r
	s.mu.Unlock()
	return nil
}

// session finds a device's session in a call, checking the sid.
func (s *SFU) session(callID, device, sid string) (*participant, error) {
	s.mu.Lock()
	r := s.rooms[callID]
	s.mu.Unlock()
	if r == nil {
		return nil, ErrNoSession
	}
	p := r.get(device)
	if p == nil || (sid != "" && p.sid != sid) {
		return nil, ErrNoSession
	}
	return p, nil
}

// Answer applies a client's answer to the server's latest offer.
func (s *SFU) Answer(callID, device, sid, sdpText string) error {
	p, err := s.session(callID, device, sid)
	if err != nil {
		return err
	}
	return p.answer(sdpText)
}

// ICECandidate is a trickled candidate as browsers write it.
type ICECandidate struct {
	Candidate     string  `json:"candidate"`
	SDPMid        *string `json:"sdpMid,omitempty"`
	SDPMLineIndex *uint16 `json:"sdpMLineIndex,omitempty"`
}

// Candidate adds a client's trickled ICE candidate (optional: homewren is
// ICE-lite and learns clients' addresses from their checks).
func (s *SFU) Candidate(callID, device, sid string, c ICECandidate) error {
	p, err := s.session(callID, device, sid)
	if err != nil {
		return err
	}
	return p.candidate(webrtc.ICECandidateInit{Candidate: c.Candidate, SDPMid: c.SDPMid, SDPMLineIndex: c.SDPMLineIndex})
}

// Mute records what the device says it publishes.
func (s *SFU) Mute(callID, device, sid string, audio, video, screen bool) error {
	p, err := s.session(callID, device, sid)
	if err != nil {
		return err
	}
	p.setMute(audio, video, screen)
	return nil
}

// DTMF passes dial-pad keys from a device in a call to the bridge that
// carries it (spec §10.11).
func (s *SFU) DTMF(callID, device, sid, digits string) error {
	p, err := s.session(callID, device, sid)
	if err != nil {
		return err
	}
	for _, o := range p.room.list() {
		if o.who.Carrier && o != p {
			o.send(frame(dtmfFrame{Op: "call.dtmf", Call: callID, SID: o.sid, Digits: digits}))
			return nil
		}
	}
	return ErrNoSession
}

// Leave closes a device's session (any sid when sid is "").
func (s *SFU) Leave(callID, device, sid, reason string) {
	if p, err := s.session(callID, device, sid); err == nil {
		p.close(reason)
	}
}

// Detach forgets a signalling sink (its WebSocket closed). Its sessions
// keep their media; they close if no socket re-attaches within a while.
func (s *SFU) Detach(sig Signal) {
	for _, r := range s.roomList() {
		for _, p := range r.list() {
			p.detach(sig)
		}
	}
}

// Connected lists the devices whose media is connected in a call: for people
// on other servers, the one device their row has here.
func (s *SFU) Connected(callID string) []string {
	s.mu.Lock()
	r := s.rooms[callID]
	s.mu.Unlock()
	out := []string{}
	if r == nil {
		return out
	}
	for _, p := range r.list() {
		if p.isConnected() {
			d, _, _ := strings.Cut(p.who.Device, "#")
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

// Sessions lists everyone with a session in a call, connected or not.
func (s *SFU) Sessions(callID string) []Who {
	s.mu.Lock()
	r := s.rooms[callID]
	s.mu.Unlock()
	if r == nil {
		return nil
	}
	ps := r.list()
	out := make([]Who, len(ps))
	for i, p := range ps {
		out[i] = p.who
	}
	return out
}

// Calls lists the calls that have sessions.
func (s *SFU) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.rooms))
	for id := range s.rooms {
		out = append(out, id)
	}
	return out
}

// CloseCall ends every session in a call.
func (s *SFU) CloseCall(callID, reason string) {
	s.mu.Lock()
	r := s.rooms[callID]
	s.mu.Unlock()
	if r != nil {
		r.closeAll(reason)
	}
}

func (s *SFU) roomList() []*room {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*room, 0, len(s.rooms))
	for _, r := range s.rooms {
		out = append(out, r)
	}
	return out
}

func (s *SFU) removeRoom(r *room) {
	s.mu.Lock()
	if s.rooms[r.id] == r {
		delete(s.rooms, r.id)
	}
	s.mu.Unlock()
}

// Stats is a snapshot for the admin view and tests.
type Stats struct {
	Calls, Sessions       int
	PacketsIn, PacketsOut uint64
	BytesIn, BytesOut     uint64
	DroppedOverCap        uint64
}

// Stats sums the counters of every live track.
func (s *SFU) Stats() Stats {
	var st Stats
	for _, r := range s.roomList() {
		st.Calls++
		for _, p := range r.list() {
			st.Sessions++
			for _, u := range p.published() {
				st.PacketsIn += u.packetsIn.Load()
				st.BytesIn += u.bytesIn.Load()
				st.DroppedOverCap += u.dropped.Load()
			}
			for _, d := range p.slotList() {
				st.PacketsOut += d.packetsOut.Load()
				st.BytesOut += d.bytesOut.Load()
			}
		}
	}
	return st
}

// frame marshals a server → client frame.
func frame(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("sfu: marshal: %v", err)
	}
	return b
}
