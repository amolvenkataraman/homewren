// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/pion/webrtc/v4"
)

// HOMEWREN_MEDIA_IPS may name only a public address; the LAN addresses of local
// access are offered beside it, as they are when a call starts.
func TestLocalMediaAddresses(t *testing.T) {
	local := []net.IP{net.ParseIP("192.168.1.10")}
	s, err := New(Config{UDP: "127.0.0.1:0", TCP: "127.0.0.1:0", IPs: []string{"203.0.113.5"}, Local: func() []net.IP { return local }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	offered := func() string {
		pc, err := s.engine(false).NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		defer pc.Close()
		if _, err := pc.CreateDataChannel("x", nil); err != nil {
			t.Fatal(err)
		}
		done := webrtc.GatheringCompletePromise(pc)
		o, err := pc.CreateOffer(nil)
		if err == nil {
			err = pc.SetLocalDescription(o)
		}
		if err != nil {
			t.Fatal(err)
		}
		<-done
		return pc.LocalDescription().SDP
	}
	if sdp := offered(); !strings.Contains(sdp, "203.0.113.5") || !strings.Contains(sdp, "192.168.1.10") {
		t.Fatalf("offer lacks an address:\n%s", sdp)
	}
	// The laptop server moved to another network.
	local = []net.IP{net.ParseIP("10.1.2.3")}
	if sdp := offered(); !strings.Contains(sdp, "10.1.2.3") || strings.Contains(sdp, "192.168.1.10") {
		t.Fatalf("offer after moving:\n%s", sdp)
	}
	if !slices.Contains(s.Candidates(), "udp "+net.JoinHostPort("10.1.2.3", strings.TrimPrefix(s.udp.LocalAddr().String(), "127.0.0.1:"))) {
		t.Fatalf("candidates %v", s.Candidates())
	}
}
