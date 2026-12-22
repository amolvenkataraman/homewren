// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"hcpd/internal/safe"
)

// XMPP apps in a call (spec §14.14). They know calls between two people
// only: one audio and one video stream, each both ways, set up by Jingle
// (internal/xmpp/jingle.go), which is turned into SDP here. So an app's
// session has two fixed slots, filled with the other person's microphone
// and with their screen or camera.
//
// They run against full ICE: when this server calls, the app is the
// controlled side, and with ICE-lite here too neither would pick a path.
// Dino doesn't bundle, so its audio and video have a PeerConnection each.

const appSetup = 30 * time.Second // from the offer or answer to connected

// AppMedia is what an XMPP app's session carries.
type AppMedia struct {
	Video  bool
	Split  bool     // a PeerConnection each for audio and video
	Public bool     // an app of somebody elsewhere: public addresses only, theirs and ours
	Offer  []string // the app's offers, one for each PeerConnection; nil: we offer
}

type appLeg struct {
	pcs    []*webrtc.PeerConnection
	fill   sync.Mutex
	theirs bool // the app offered
	addr   func(netip.Addr) bool
}

// appAddr: which addresses an app may be at. Private ones are where the
// household is, but this machine's own programs and what is only on its
// wire are nobody's app: an app can't make the server knock there.
func (s *SFU) appAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() { // unless it serves this machine only (tests)
		return slices.ContainsFunc(s.cfg.IPs, func(a string) bool { x, err := netip.ParseAddr(a); return err == nil && x.IsLoopback() })
	}
	return !ip.IsLinkLocalUnicast() && ip != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

func (s *SFU) appAPI(ips []net.IP, port int) (*webrtc.API, error) {
	return newAPI(s.fullICE(ips, port), false, "urn:ietf:params:rtp-hdrext:sdes:mid")
}

func (s *SFU) newApp(who Who, sid string, sig Signal, m AppMedia) (*participant, error) {
	s.engine(false) // the addresses this machine has now
	s.apiMu.Lock()
	api := s.apps
	s.apiMu.Unlock()
	leg := &appLeg{theirs: m.Offer != nil, addr: s.appAddr}
	if m.Public {
		leg.addr = PublicIP
	}
	p := &participant{who: who, sid: sid, sig: sig, app: leg, made: time.Now(), publishing: [3]bool{true, m.Video, false}}
	kinds := []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio}
	if m.Video {
		kinds = append(kinds, webrtc.RTPCodecTypeVideo)
	}
	for i, kind := range kinds {
		if i == 0 || m.Split {
			pc, err := api.NewPeerConnection(webrtc.Configuration{ // no ICE servers, ever
				BundlePolicy: webrtc.BundlePolicyMaxBundle, RTCPMuxPolicy: webrtc.RTCPMuxPolicyRequire})
			if err != nil {
				p.closePCs()
				return nil, err
			}
			leg.pcs = append(leg.pcs, pc)
			first := i == 0
			pc.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
				defer safe.Recover("call track")
				p.onAppTrack(pc, remote, recv)
			})
			pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
				defer safe.Recover("call state")
				if first || st != webrtc.PeerConnectionStateConnected { // sound is what makes someone be there
					p.onState(st)
				}
			})
		}
		pc := leg.pcs[len(leg.pcs)-1]
		d := newDownTrack(p, kind, i)
		tx, err := pc.AddTransceiverFromTrack(d, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv})
		if err != nil {
			p.closePCs()
			return nil, err
		}
		d.tx, p.pubTx[i] = tx, tx
		p.slots = append(p.slots, d)
		go func(s *webrtc.RTPSender) {
			defer safe.Recover("call RTCP reader")
			d.readRTCP(s)
		}(tx.Sender())
	}
	p.pc = leg.pcs[0]
	return p, nil
}

func (p *participant) closePCs() {
	if p.app == nil {
		p.pc.Close()
		return
	}
	for _, pc := range p.app.pcs {
		pc.Close()
	}
}

// JoinApp starts an XMPP app's media session. The caller has checked that
// who may be in the call. It returns our offers, or our answers to the app's.
func (s *SFU) JoinApp(callID string, who Who, sid string, sig Signal, m AppMedia) ([]string, error) {
	if !ValidSID(sid) {
		return nil, ErrBadSID
	}
	if old, _ := s.session(callID, who.Device, ""); old != nil {
		old.close(ReasonReplaced)
	}
	p, err := s.newApp(who, sid, sig, m)
	if err != nil {
		return nil, err
	}
	var out []string
	if m.Offer != nil {
		if len(m.Offer) != len(p.app.pcs) {
			p.discard()
			return nil, ErrLink
		}
		if err := p.setRemote(webrtc.SDPTypeOffer, m.Offer); err != nil {
			p.discard()
			return nil, err
		}
	}
	for _, pc := range p.app.pcs {
		text, err := localSDP(pc, m.Offer != nil)
		if err != nil {
			p.discard()
			return nil, err
		}
		out = append(out, linkCandidates(text, linkAddrs(m.Public)))
	}
	if err := s.place(callID, p); err != nil {
		p.discard()
		return nil, err
	}
	p.room.added(p)
	return out, nil
}

func localSDP(pc *webrtc.PeerConnection, answer bool) (string, error) {
	var d webrtc.SessionDescription
	var err error
	if answer {
		d, err = pc.CreateAnswer(nil)
	} else {
		d, err = pc.CreateOffer(nil)
	}
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(d); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		return "", errors.New("gathering timed out")
	}
	return pc.LocalDescription().SDP, nil
}

func (p *participant) setRemote(t webrtc.SDPType, texts []string) error {
	for i, text := range texts {
		text, err := checkLinkSDP(text, p.app.addr)
		if err != nil {
			return err
		}
		if err := p.app.pcs[i].SetRemoteDescription(webrtc.SessionDescription{Type: t, SDP: text}); err != nil {
			return errors.Join(ErrLink, err)
		}
	}
	return nil
}

// AnswerApp applies the app's answers to our offers.
func (s *SFU) AnswerApp(callID, device, sid string, answers []string) error {
	p, err := s.session(callID, device, sid)
	if err != nil {
		return err
	}
	if p.app == nil || p.app.theirs || len(answers) != len(p.app.pcs) {
		return ErrLink
	}
	if err := p.setRemote(webrtc.SDPTypeAnswer, answers); err != nil {
		p.close(ReasonFailed)
		return err
	}
	return nil
}

// CandidateApp adds an address of the app's: n is 0 for audio (and all of a
// bundled session), 1 for the video of a split one.
func (s *SFU) CandidateApp(callID, device, sid string, n int, candidate string) error {
	p, err := s.session(callID, device, sid)
	if err != nil {
		return err
	}
	if p.app == nil {
		return ErrLink
	}
	if n >= len(p.app.pcs) {
		n = 0
	}
	p.mu.Lock()
	p.candidates++
	many := p.candidates > maxCandidates
	p.mu.Unlock()
	if many {
		return errors.New("too many candidates")
	}
	if len(candidate) > 512 || !linkCandidate(candidate, p.app.addr) {
		return nil // TCP, a name, or nonsense: nothing we use
	}
	mline := uint16(0)
	return p.app.pcs[n].AddICECandidate(webrtc.ICECandidateInit{Candidate: "candidate:" + candidate, SDPMLineIndex: &mline})
}

func (p *participant) onAppTrack(pc *webrtc.PeerConnection, remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
	src := 0
	if remote.Kind() == webrtc.RTPCodecTypeVideo {
		src = 1
	}
	u := newUpTrack(p, src, remote, recv)
	u.pc = pc
	p.takeTrack(src, u)
}

// fill puts the other people's tracks in the app's slots: the first
// microphone, and a screen before a camera.
func (p *participant) fill() {
	p.app.fill.Lock()
	defer p.app.fill.Unlock()
	p.mu.Lock()
	closed, r := p.closed, p.room
	p.mu.Unlock()
	if r == nil {
		return
	}
	var want [2]*upTrack
	if !closed {
		have := [2]int{99, 99}
		for _, o := range r.list() {
			if o == p || o.who.User == p.who.User {
				continue
			}
			e := o.rosterEntry()
			for _, u := range o.published() {
				slot, rank := 0, 0
				switch {
				case u.stopped.Load():
					continue
				case u.source == 2 && e.Screen:
					slot, rank = 1, 0
				case u.source == 1 && e.Video:
					slot, rank = 1, 1
				case u.source != 0:
					slot, rank = 1, 2
				}
				if rank < have[slot] {
					want[slot], have[slot] = u, rank
				}
			}
		}
	}
	for i, d := range p.slotList() {
		// Keep what plays while it is as good as anything else.
		old := d.source()
		if old == want[i] {
			continue
		}
		if i == 0 && old != nil && !old.stopped.Load() && want[0] != nil && slices.Contains(old.owner.published(), old) {
			continue
		}
		d.setSource(want[i])
		if old != nil {
			old.removeSub(d)
		}
		if want[i] != nil {
			want[i].addSub(d)
		}
	}
}
