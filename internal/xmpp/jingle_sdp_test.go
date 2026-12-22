// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"strings"
	"testing"

	"github.com/pion/webrtc/v4"
)

func parseXML(t *testing.T, s string) *Element {
	t.Helper()
	el, err := NewReader(strings.NewReader(s)).Next()
	if err != nil {
		t.Fatal(err)
	}
	return el
}

const (
	testFP   = "8E:00:47:5F:0B:81:91:63:D0:2D:29:CE:B8:4A:0E:12:6B:B0:75:AA:3F:47:63:52:0B:F0:2B:C2:7A:21:5E:B3"
	testCand = `<candidate component="1" foundation="1" generation="0" id="a" ip="192.168.1.9" network="0" port="40000" priority="2122260223" protocol="udp" type="host"/>`
)

// Written out the way each app writes it, not by this package.
var testOffers = map[string]string{
	"Conversations": `<jingle xmlns="urn:xmpp:jingle:1" action="session-initiate" sid="abc" initiator="alice@h/x">
<group xmlns="urn:xmpp:jingle:apps:grouping:0" semantics="BUNDLE"><content name="0"/><content name="1"/></group>
<content creator="initiator" name="0" senders="both"><description xmlns="urn:xmpp:jingle:apps:rtp:1" media="audio">
<payload-type id="111" name="opus" clockrate="48000" channels="2"><parameter name="minptime" value="10"/><parameter name="useinbandfec" value="1"/><rtcp-fb xmlns="urn:xmpp:jingle:apps:rtp:rtcp-fb:0" type="transport-cc"/></payload-type>
<payload-type id="63" name="red" clockrate="48000" channels="2"><parameter name="" value="111/111"/></payload-type><payload-type id="9" name="G722" clockrate="8000"/>
<rtp-hdrext xmlns="urn:xmpp:jingle:apps:rtp:rtp-hdrext:0" id="1" uri="urn:ietf:params:rtp-hdrext:ssrc-audio-level"/><rtp-hdrext xmlns="urn:xmpp:jingle:apps:rtp:rtp-hdrext:0" id="4" uri="urn:ietf:params:rtp-hdrext:sdes:mid"/>
<extmap-allow-mixed xmlns="urn:xmpp:jingle:apps:rtp:rtp-hdrext:0"/><source xmlns="urn:xmpp:jingle:apps:rtp:ssma:0" ssrc="1001"><parameter name="cname" value="q"/><parameter name="msid" value="my-media-stream my-audio-track"/></source><rtcp-mux/></description>
<transport xmlns="urn:xmpp:jingle:transports:ice-udp:1" ufrag="fTsS" pwd="fH2ybIXWf1ZbKfDpaGA0C6hK"><trickle xmlns="http://gultsch.de/xmpp/drafts/jingle/transports/ice-udp/option"/><renomination xmlns="http://gultsch.de/xmpp/drafts/jingle/transports/ice-udp/option"/><fingerprint xmlns="urn:xmpp:jingle:apps:dtls:0" hash="sha-256" setup="actpass">` + testFP + `</fingerprint></transport></content>
<content creator="initiator" name="1" senders="both"><description xmlns="urn:xmpp:jingle:apps:rtp:1" media="video">
<payload-type id="96" name="VP8" clockrate="90000"><rtcp-fb xmlns="urn:xmpp:jingle:apps:rtp:rtcp-fb:0" type="nack" subtype="pli"/><rtcp-fb xmlns="urn:xmpp:jingle:apps:rtp:rtcp-fb:0" type="goog-remb"/></payload-type><payload-type id="97" name="rtx" clockrate="90000"><parameter name="apt" value="96"/></payload-type><payload-type id="98" name="VP9" clockrate="90000"/>
<rtp-hdrext xmlns="urn:xmpp:jingle:apps:rtp:rtp-hdrext:0" id="4" uri="urn:ietf:params:rtp-hdrext:sdes:mid"/><source xmlns="urn:xmpp:jingle:apps:rtp:ssma:0" ssrc="2002"/><source xmlns="urn:xmpp:jingle:apps:rtp:ssma:0" ssrc="2001"/><ssrc-group xmlns="urn:xmpp:jingle:apps:rtp:ssma:0" semantics="FID"><source ssrc="2001"/><source ssrc="2002"/></ssrc-group><rtcp-mux/></description>
<transport xmlns="urn:xmpp:jingle:transports:ice-udp:1" ufrag="fTsS" pwd="fH2ybIXWf1ZbKfDpaGA0C6hK"><fingerprint xmlns="urn:xmpp:jingle:apps:dtls:0" hash="sha-256" setup="actpass">` + testFP + `</fingerprint></transport></content></jingle>`,
	"Dino": `<jingle xmlns="urn:xmpp:jingle:1" action="session-initiate" sid="def" initiator="alice@h/dino">
<content name="video" creator="initiator" senders="both"><description xmlns="urn:xmpp:jingle:apps:rtp:1" media="video"><payload-type id="98" name="VP8" clockrate="90000"/><rtcp-mux/></description>
<transport xmlns="urn:xmpp:jingle:transports:ice-udp:1" ufrag="Ab1+" pwd="0123456789abcdefghijkl"><fingerprint xmlns="urn:xmpp:jingle:apps:dtls:0" hash="sha-256" setup="actpass">` + testFP + `</fingerprint>` + testCand + `</transport></content>
<content name="voice" creator="initiator" senders="both"><description xmlns="urn:xmpp:jingle:apps:rtp:1" media="audio"><payload-type id="99" name="opus" clockrate="48000" channels="2"/><rtcp-mux/></description>
<transport xmlns="urn:xmpp:jingle:transports:ice-udp:1" ufrag="Cd2/" pwd="0123456789abcdefghijkl"><fingerprint xmlns="urn:xmpp:jingle:apps:dtls:0" hash="sha-256" setup="actpass">` + testFP + `</fingerprint>` + testCand + `</transport></content></jingle>`,
}

func TestJingleSDP(t *testing.T) {
	c := testOffers["Conversations"]
	m, err := parseJingle(parseXML(t, c), true)
	if err != nil {
		t.Fatal(err)
	}
	texts := m.sdps()
	if !m.bundle || m.split() || len(texts) != 1 {
		t.Fatalf("one bundled session: %v %d", m.bundle, len(texts))
	}
	for _, want := range []string{"a=group:BUNDLE 0 1", "m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n", "m=video 9 UDP/TLS/RTP/SAVPF 96\r\n", "a=fmtp:111 minptime=10;useinbandfec=1",
		"a=rtcp-fb:96 nack pli", "a=extmap:4 " + midURI, "a=ssrc:1001 ", "a=ssrc:2001 ", "a=setup:actpass", "a=ice-ufrag:fTsS"} {
		if !strings.Contains(texts[0], want) {
			t.Errorf("no %q in\n%s", want, texts[0])
		}
	}
	d, err := parseJingle(parseXML(t, testOffers["Dino"]), true)
	if err != nil {
		t.Fatal(err)
	}
	if texts := d.sdps(); !d.split() || len(texts) != 2 || !strings.Contains(texts[0], "opus") || !strings.Contains(texts[1], "VP8") || d.contents[0].name != "voice" ||
		!strings.Contains(texts[0], "a=candidate:1 1 udp 2122260223 192.168.1.9 40000 typ host") {
		t.Fatalf("two sessions, sound first: %+v", d)
	}
	// The engine takes them.
	for name, m := range map[string]*jMedia{"Conversations": m, "Dino": d} {
		for _, text := range m.sdps() {
			pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatal(err)
			}
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: text}); err != nil {
				t.Errorf("%s: %v\n%s", name, err, text)
			}
			pc.Close()
		}
	}
}

// Nothing an app writes can add a line to the SDP, and what isn't encrypted
// or isn't a call is refused.
func TestJingleSDPHostile(t *testing.T) {
	d := testOffers["Dino"]
	for name, s := range map[string]string{
		"no fingerprint": strings.ReplaceAll(strings.ReplaceAll(d, `<fingerprint xmlns="urn:xmpp:jingle:apps:dtls:0" hash="sha-256" setup="actpass">`+testFP+`</fingerprint>`, ""), "\n", ""),
		"ufrag":          strings.Replace(d, `ufrag="Cd2/"`, `ufrag="Cd2/&#13;&#10;a=candidate:1 1 udp 1 10.0.0.1 1 typ host"`, 1),
		"name":           strings.Replace(d, `name="voice"`, `name="voice&#10;a=x"`, 1),
		"hash":           strings.Replace(d, `hash="sha-256"`, `hash="sha-1"`, 1),
		"no sound":       strings.Replace(d, `media="audio"`, `media="video"`, 1),
		"codec":          strings.Replace(d, `name="opus"`, `name="G729"`, 1),
		"payload id":     strings.Replace(d, `id="99"`, `id="99 100&#10;a=x"`, 1),
	} {
		if m, err := parseJingle(parseXML(t, s), true); err == nil {
			t.Errorf("%s: taken:\n%s", name, strings.Join(m.sdps(), "\n"))
		}
	}
	for _, c := range []string{
		strings.Replace(testCand, "192.168.1.9", "evil.example", 1),
		strings.Replace(testCand, `foundation="1"`, `foundation="1 1 udp 1 10.0.0.1 1 typ host&#10;a=x"`, 1),
		strings.Replace(testCand, `protocol="udp"`, `protocol="tcp"`, 1),
		strings.Replace(testCand, `port="40000"`, `port="70000"`, 1),
	} {
		if s, ok := candidateLine(parseXML(t, c)); ok {
			t.Errorf("candidate taken: %q", s)
		}
	}
}
