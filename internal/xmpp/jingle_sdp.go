// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pion/sdp/v3"
)

// Jingle (XEP-0166, 0167, 0176, 0320, 0338, 0339, 0293, 0294) to and from
// the SDP the media server speaks. Only what a call needs crosses: one
// Opus audio and one VP8 video content. SDP is made of lines, so every value
// from the app is checked against what it may be before it goes into one.

const (
	nsJingle  = "urn:xmpp:jingle:1"
	nsJRTP    = "urn:xmpp:jingle:apps:rtp:1"
	nsJInfo   = "urn:xmpp:jingle:apps:rtp:info:1"
	nsJFB     = "urn:xmpp:jingle:apps:rtp:rtcp-fb:0"
	nsJExt    = "urn:xmpp:jingle:apps:rtp:rtp-hdrext:0"
	nsJSSMA   = "urn:xmpp:jingle:apps:rtp:ssma:0"
	nsJDTLS   = "urn:xmpp:jingle:apps:dtls:0"
	nsJICE    = "urn:xmpp:jingle:transports:ice-udp:1"
	nsJGroup  = "urn:xmpp:jingle:apps:grouping:0"
	midURI    = "urn:ietf:params:rtp-hdrext:sdes:mid"
	maxAppCnt = 16 // candidates in one content
)

var (
	errJingle = errors.New("not a call this server can carry")

	jName   = regexp.MustCompile(`^[A-Za-z0-9._~+-]{1,64}$`)
	jICE    = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{4,256}$`)
	jFinger = regexp.MustCompile(`^([0-9A-Fa-f]{2}:){15,63}[0-9A-Fa-f]{2}$`)
	jHash   = regexp.MustCompile(`^sha-(256|384|512)$`)
	jParam  = regexp.MustCompile(`^[A-Za-z0-9=.,+/-]{1,64}$`)
	jIP     = regexp.MustCompile(`^[0-9A-Fa-f:.]{3,45}$`)
)

// jContent is one content of a session as this server needs it.
type jContent struct {
	name  string
	media string // audio | video
	sdp   string // its media section
}

// jMedia is a session's contents: audio, then video if there is any.
type jMedia struct {
	contents []jContent
	bundle   bool
}

func (m *jMedia) video() bool { return len(m.contents) == 2 }
func (m *jMedia) split() bool { return m.video() && !m.bundle }

// num reads a decimal number in [0, max], as it goes into SDP.
func num(s string, max uint64) (string, bool) {
	n, err := strconv.ParseUint(s, 10, 64)
	return strconv.FormatUint(n, 10), err == nil && n <= max
}

// parseJingle reads the contents of a session-initiate or -accept.
// initiator: the app is the initiator.
func parseJingle(j *Element, initiator bool) (*jMedia, error) {
	m := &jMedia{}
	for _, c := range j.Children {
		if c.Name() != "content" || c.NS() != nsJingle {
			continue
		}
		d := c.Child(nsJRTP, "description")
		t := c.Child(nsJICE, "transport")
		jc := jContent{name: c.Get("name")}
		if d == nil || t == nil || !jName.MatchString(jc.name) || len(m.contents) == 2 {
			return nil, errJingle
		}
		if jc.media = d.Get("media"); jc.media == "" {
			jc.media = c.Get("name")
		}
		if jc.media != "audio" && jc.media != "video" ||
			slices.ContainsFunc(m.contents, func(o jContent) bool { return o.media == jc.media || o.name == jc.name }) {
			return nil, errJingle
		}
		text, err := mediaSection(jc, d, t, c.Get("senders"), initiator)
		if err != nil {
			return nil, err
		}
		jc.sdp = text
		m.contents = append(m.contents, jc)
	}
	slices.SortStableFunc(m.contents, func(a, b jContent) int { return strings.Compare(a.media, b.media) })
	if len(m.contents) == 0 || m.contents[0].media != "audio" {
		return nil, errJingle
	}
	if g := j.Child(nsJGroup, "group"); g != nil && g.Get("semantics") == "BUNDLE" {
		n := 0
		for _, c := range g.Children {
			if slices.ContainsFunc(m.contents, func(o jContent) bool { return o.name == c.Get("name") }) {
				n++
			}
		}
		m.bundle = n >= len(m.contents)
	}
	return m, nil
}

func mediaSection(jc jContent, d, t *Element, senders string, initiator bool) (string, error) {
	codec, clock := "opus", "48000"
	if jc.media == "video" {
		codec, clock = "vp8", "90000"
	}
	var pt string
	var pay *Element
	for _, p := range d.Children {
		if p.Name() == "payload-type" && strings.EqualFold(p.Get("name"), codec) && (p.Get("clockrate") == clock || p.Get("clockrate") == "") {
			if id, ok := num(p.Get("id"), 127); ok {
				pt, pay = id, p
				break
			}
		}
	}
	ufrag, pwd := t.Get("ufrag"), t.Get("pwd")
	f := t.Child(nsJDTLS, "fingerprint")
	if pay == nil || f == nil || !jICE.MatchString(ufrag) || !jICE.MatchString(pwd) { // no fingerprint: not encrypted
		return "", errJingle
	}
	hash, finger, setup := strings.ToLower(f.Get("hash")), strings.TrimSpace(f.Text), f.Get("setup")
	if !jHash.MatchString(hash) || !jFinger.MatchString(finger) || !slices.Contains([]string{"actpass", "active", "passive"}, setup) {
		return "", errJingle
	}
	var b strings.Builder
	line := func(parts ...string) { b.WriteString(strings.Join(parts, "") + "\r\n") }
	line("m=", jc.media, " 9 UDP/TLS/RTP/SAVPF ", pt)
	line("c=IN IP4 0.0.0.0")
	line("a=mid:", jc.name)
	mine, theirs := "initiator", "responder" // mine: the app's side
	if !initiator {
		mine, theirs = theirs, mine
	}
	switch senders {
	case "", "both":
		line("a=sendrecv")
	case mine:
		line("a=sendonly")
	case theirs:
		line("a=recvonly")
	default:
		line("a=inactive")
	}
	line("a=rtcp-mux")
	line("a=ice-ufrag:", ufrag)
	line("a=ice-pwd:", pwd)
	line("a=fingerprint:", hash, " ", finger)
	line("a=setup:", setup)
	if codec == "opus" {
		line("a=rtpmap:", pt, " opus/48000/2")
	} else {
		line("a=rtpmap:", pt, " VP8/90000")
	}
	var params []string
	for _, p := range pay.Children {
		n, v := p.Get("name"), p.Get("value")
		if p.Name() == "parameter" && jParam.MatchString(n) && jParam.MatchString(v) && len(params) < 16 {
			params = append(params, n+"="+v)
		}
	}
	if len(params) > 0 {
		line("a=fmtp:", pt, " ", strings.Join(params, ";"))
	}
	for _, fb := range [][2]string{{"nack", ""}, {"nack", "pli"}, {"ccm", "fir"}, {"goog-remb", ""}, {"transport-cc", ""}} {
		if slices.ContainsFunc(append(slices.Clone(pay.Children), d.Children...), func(e *Element) bool {
			return e.NS() == nsJFB && e.Name() == "rtcp-fb" && e.Get("type") == fb[0] && e.Get("subtype") == fb[1]
		}) {
			line(strings.TrimSpace("a=rtcp-fb:" + pt + " " + fb[0] + " " + fb[1]))
		}
	}
	for _, e := range d.Children {
		if e.NS() == nsJExt && e.Name() == "rtp-hdrext" && (e.Get("uri") == midURI || e.Get("uri") == sdp.AudioLevelURI && codec == "opus") {
			if id, ok := num(e.Get("id"), 14); ok && id != "0" {
				line("a=extmap:", id, " ", e.Get("uri"))
			}
		}
	}
	if ssrc, ok := num(firstSource(d), 1<<32-1); ok && ssrc != "0" {
		line("a=ssrc:", ssrc, " cname:app")
		line("a=ssrc:", ssrc, " msid:app ", jc.media)
	}
	n := 0
	for _, c := range t.Children {
		if s, ok := candidateLine(c); ok && n < maxAppCnt {
			line("a=candidate:", s)
			n++
		}
	}
	return b.String(), nil
}

// firstSource is the SSRC of the media itself, not of its resends (RTX).
func firstSource(d *Element) string {
	for _, g := range d.Children {
		if g.NS() == nsJSSMA && g.Name() == "ssrc-group" && g.Get("semantics") == "FID" {
			if s := g.Child("", "source"); s != nil {
				return s.Get("ssrc")
			}
		}
	}
	for _, s := range d.Children {
		if s.NS() == nsJSSMA && s.Name() == "source" {
			return s.Get("ssrc")
		}
	}
	return ""
}

// candidateLine is a Jingle ICE candidate as in SDP, without "candidate:".
func candidateLine(c *Element) (string, bool) {
	if c.Name() != "candidate" || !strings.EqualFold(c.Get("protocol"), "udp") || !jIP.MatchString(c.Get("ip")) || c.Get("component") != "1" {
		return "", false
	}
	port, ok1 := num(c.Get("port"), 65535)
	prio, ok2 := num(c.Get("priority"), 1<<32-1)
	typ := c.Get("type")
	if !ok1 || !ok2 || !jParam.MatchString(c.Get("foundation")) || !slices.Contains([]string{"host", "srflx", "prflx", "relay"}, typ) {
		return "", false
	}
	return c.Get("foundation") + " 1 udp " + prio + " " + c.Get("ip") + " " + port + " typ " + typ, true
}

// sdps is the session for the media server: one description, or one for
// each content when they aren't bundled.
func (m *jMedia) sdps() []string {
	const head = "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\n"
	if m.split() {
		group := func(c jContent) string { return "a=group:BUNDLE " + c.name + "\r\n" } // of one, which the engine wants
		return []string{head + group(m.contents[0]) + m.contents[0].sdp, head + group(m.contents[1]) + m.contents[1].sdp}
	}
	names := make([]string, len(m.contents))
	for i, c := range m.contents {
		names[i] = c.name
	}
	out := head + "a=group:BUNDLE " + strings.Join(names, " ") + "\r\n"
	for _, c := range m.contents {
		out += c.sdp
	}
	return []string{out}
}

// toJingle adds our description's contents to a session-initiate or
// -accept. names are the contents' names, audio first;
// bundle says they share a transport, to an app that knows of that.
func toJingle(j *Element, texts, names []string, creator string, bundle bool) error {
	var sections []*sdp.MediaDescription
	var heads []*sdp.SessionDescription
	for _, text := range texts {
		var d sdp.SessionDescription
		if err := d.UnmarshalString(text); err != nil {
			return err
		}
		for _, m := range d.MediaDescriptions {
			sections = append(sections, m)
			heads = append(heads, &d)
		}
	}
	if len(sections) != len(names) {
		return errJingle
	}
	if bundle && len(texts) == 1 {
		g := E(nsJGroup, "group", "semantics", "BUNDLE")
		for _, n := range names {
			g.Add(E(nsJGroup, "content", "name", n))
		}
		j.Add(g)
	}
	for i, m := range sections {
		attr := func(key string) string {
			if v, ok := m.Attribute(key); ok {
				return v
			}
			v, _ := heads[i].Attribute(key)
			return v
		}
		d := E(nsJRTP, "description", "media", m.MediaName.Media)
		t := E(nsJICE, "transport", "ufrag", attr("ice-ufrag"), "pwd", attr("ice-pwd"))
		if hash, finger, ok := strings.Cut(attr("fingerprint"), " "); ok {
			t.Add(E(nsJDTLS, "fingerprint", "hash", strings.ToLower(hash), "setup", attr("setup")).T(strings.ToUpper(finger)))
		}
		if len(m.MediaName.Formats) == 0 {
			return errJingle
		}
		pt := m.MediaName.Formats[0] // Dino reads only the first; there is only one that counts
		pay := E(nsJRTP, "payload-type", "id", pt)
		d.Add(pay)
		n := 0
		for _, a := range m.Attributes {
			v, forPT := strings.CutPrefix(a.Value, pt+" ")
			switch {
			case a.Key == "rtpmap" && forPT:
				p := strings.Split(v, "/")
				pay.Set("name", p[0])
				if len(p) > 1 {
					pay.Set("clockrate", p[1])
				}
				if len(p) > 2 {
					pay.Set("channels", p[2])
				}
			case a.Key == "fmtp" && forPT:
				for _, kv := range strings.Split(v, ";") {
					if k, x, ok := strings.Cut(strings.TrimSpace(kv), "="); ok {
						pay.Add(E(nsJRTP, "parameter", "name", k, "value", x))
					}
				}
			case a.Key == "rtcp-fb" && forPT:
				typ, sub, _ := strings.Cut(v, " ")
				pay.Add(E(nsJFB, "rtcp-fb", "type", typ, "subtype", strings.TrimSpace(sub)))
			case a.Key == "extmap":
				if id, uri, ok := strings.Cut(a.Value, " "); ok {
					id, _, _ = strings.Cut(id, "/")
					d.Add(E(nsJExt, "rtp-hdrext", "id", id, "uri", uri))
				}
			case a.Key == "ssrc":
				id, rest, _ := strings.Cut(a.Value, " ")
				k, x, _ := strings.Cut(rest, ":")
				var src *Element
				for _, e := range d.Children {
					if e.NS() == nsJSSMA && e.Get("ssrc") == id {
						src = e
					}
				}
				if src == nil {
					src = E(nsJSSMA, "source", "ssrc", id)
					d.Add(src)
				}
				if k == "cname" || k == "msid" {
					src.Add(E(nsJSSMA, "parameter", "name", k, "value", x))
				}
			case a.Key == "candidate":
				f := strings.Fields(a.Value) // foundation component protocol priority ip port typ type
				if len(f) >= 8 && f[1] == "1" {
					n++
					t.Add(E(nsJICE, "candidate", "component", "1", "foundation", f[0], "generation", "0", "id", "c"+strconv.Itoa(n),
						"ip", f[4], "port", f[5], "network", "0", "priority", f[3], "protocol", "udp", "type", f[7]))
				}
			}
		}
		d.Add(E(nsJRTP, "rtcp-mux"))
		j.Add(E(nsJingle, "content", "creator", creator, "name", names[i], "senders", "both").Add(d, t))
	}
	return nil
}
