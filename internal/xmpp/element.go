// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// Namespaces.
const (
	nsClient   = "jabber:client"
	nsStream   = "http://etherx.jabber.org/streams"
	nsStreams  = "urn:ietf:params:xml:ns:xmpp-streams"
	nsTLS      = "urn:ietf:params:xml:ns:xmpp-tls"
	nsSASL     = "urn:ietf:params:xml:ns:xmpp-sasl"
	nsBind     = "urn:ietf:params:xml:ns:xmpp-bind"
	nsSession  = "urn:ietf:params:xml:ns:xmpp-session"
	nsStanzas  = "urn:ietf:params:xml:ns:xmpp-stanzas"
	nsXML      = "http://www.w3.org/XML/1998/namespace"
	nsSM       = "urn:xmpp:sm:3"
	nsCSI      = "urn:xmpp:csi:0"
	nsPing     = "urn:xmpp:ping"
	nsRoster   = "jabber:iq:roster"
	nsDiscoI   = "http://jabber.org/protocol/disco#info"
	nsDiscoIt  = "http://jabber.org/protocol/disco#items"
	nsCarbons  = "urn:xmpp:carbons:2"
	nsForward  = "urn:xmpp:forward:0"
	nsDelay    = "urn:xmpp:delay"
	nsMAM      = "urn:xmpp:mam:2"
	nsRSM      = "http://jabber.org/protocol/rsm"
	nsData     = "jabber:x:data"
	nsSID      = "urn:xmpp:sid:0"
	nsCorrect  = "urn:xmpp:message-correct:0"
	nsRetract  = "urn:xmpp:message-retract:1"
	nsRetract0 = "urn:xmpp:message-retract:0"
	nsFasten   = "urn:xmpp:fasten:0"
	nsReact    = "urn:xmpp:reactions:0"
	nsReply    = "urn:xmpp:reply:0"
	nsFallback = "urn:xmpp:fallback:0"
	nsMarkers  = "urn:xmpp:chat-markers:0"
	nsChatSt   = "http://jabber.org/protocol/chatstates"
	nsMUC      = "http://jabber.org/protocol/muc"
	nsMUCUser  = "http://jabber.org/protocol/muc#user"
	nsMUCAdmin = "http://jabber.org/protocol/muc#admin"
	nsMUCOwner = "http://jabber.org/protocol/muc#owner"
	nsConfInv  = "jabber:x:conference"
	nsPrivate  = "jabber:iq:private"
	nsBookmark = "storage:bookmarks"
	nsUpload   = "urn:xmpp:http:upload:0"
	nsOOB      = "jabber:x:oob"
	nsPush     = "urn:xmpp:push:0"
	nsPubSub   = "http://jabber.org/protocol/pubsub"
	nsVCard    = "vcard-temp"
	nsOMEMO    = "eu.siacs.conversations.axolotl"
	nsOMEMO2   = "urn:xmpp:omemo:2"
	nsOX       = "urn:xmpp:openpgp:0"
	nsPGP      = "jabber:x:encrypted"
	nsEME      = "urn:xmpp:eme:0"
	nsVersion  = "jabber:iq:version"
)

// Element is a generic XML element: enough of a DOM for stanzas.
type Element struct {
	XMLName  xml.Name
	Attr     []xml.Attr `xml:",any,attr"`
	Children []*Element `xml:",any"`
	Text     string     `xml:",chardata"`
}

// E makes an element; attrs are name, value pairs. Empty values are skipped.
func E(ns, local string, attrs ...string) *Element {
	e := &Element{XMLName: xml.Name{Space: ns, Local: local}}
	for i := 0; i+1 < len(attrs); i += 2 {
		e.Set(attrs[i], attrs[i+1])
	}
	return e
}

// Add appends children and returns e.
func (e *Element) Add(children ...*Element) *Element {
	for _, c := range children {
		if c != nil {
			e.Children = append(e.Children, c)
		}
	}
	return e
}

// T sets the text and returns e.
func (e *Element) T(text string) *Element { e.Text = text; return e }

// Set sets (or with an empty value, removes) an attribute.
func (e *Element) Set(name, value string) *Element {
	for i, a := range e.Attr {
		if a.Name.Local == name && a.Name.Space == "" {
			if value == "" {
				e.Attr = append(e.Attr[:i], e.Attr[i+1:]...)
			} else {
				e.Attr[i].Value = value
			}
			return e
		}
	}
	if value != "" {
		e.Attr = append(e.Attr, xml.Attr{Name: xml.Name{Local: name}, Value: value})
	}
	return e
}

// Get returns an attribute (no namespace).
func (e *Element) Get(name string) string {
	if e == nil {
		return ""
	}
	for _, a := range e.Attr {
		if a.Name.Local == name && (a.Name.Space == "" || a.Name.Space == e.XMLName.Space) {
			return a.Value
		}
	}
	return ""
}

// Name is the local name.
func (e *Element) Name() string { return e.XMLName.Local }

// NS is the namespace.
func (e *Element) NS() string { return e.XMLName.Space }

// Child returns the first child with this namespace (any if "") and local name.
func (e *Element) Child(ns, local string) *Element {
	if e == nil {
		return nil
	}
	for _, c := range e.Children {
		if c.XMLName.Local == local && (ns == "" || c.XMLName.Space == ns) {
			return c
		}
	}
	return nil
}

// ChildNS returns the first child in a namespace.
func (e *Element) ChildNS(ns string) *Element {
	if e == nil {
		return nil
	}
	for _, c := range e.Children {
		if c.XMLName.Space == ns {
			return c
		}
	}
	return nil
}

// ChildText is the text of a child, or "".
func (e *Element) ChildText(ns, local string) string {
	if c := e.Child(ns, local); c != nil {
		return c.Text
	}
	return ""
}

// Bytes serializes the element as a top-level stanza in a jabber:client stream.
func (e *Element) Bytes() []byte {
	var b bytes.Buffer
	e.write(&b, nsClient)
	return b.Bytes()
}

func (e *Element) String() string { return string(e.Bytes()) }

// BytesIn serializes a stanza for a stream whose default namespace is
// streamNS (jabber:server between servers): jabber:client elements are
// written in it.
func (e *Element) BytesIn(streamNS string) []byte {
	var b bytes.Buffer
	e.writeSub(&b, streamNS, streamNS)
	return b.Bytes()
}

// renamespace moves elements from one namespace to another (jabber:server
// stanzas are handled as jabber:client).
func (e *Element) renamespace(from, to string) {
	if e.XMLName.Space == from {
		e.XMLName.Space = to
	}
	for _, c := range e.Children {
		c.renamespace(from, to)
	}
}

func esc(b *bytes.Buffer, s string) { xml.EscapeText(b, []byte(s)) }

func (e *Element) write(b *bytes.Buffer, parentNS string) { e.writeSub(b, parentNS, nsClient) }

// writeSub writes e; elements in jabber:client are written in client.
func (e *Element) writeSub(b *bytes.Buffer, parentNS, client string) {
	space := e.XMLName.Space
	if space == nsClient {
		space = client
	}
	b.WriteByte('<')
	b.WriteString(e.XMLName.Local)
	if space != parentNS {
		b.WriteString(` xmlns="`)
		esc(b, space)
		b.WriteByte('"')
	}
	for _, a := range e.Attr {
		if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
			continue
		}
		b.WriteByte(' ')
		switch a.Name.Space {
		case "", e.XMLName.Space:
		case nsXML, "xml":
			b.WriteString("xml:")
		default:
			continue // other namespaced attributes are dropped
		}
		b.WriteString(a.Name.Local)
		b.WriteString(`="`)
		esc(b, a.Value)
		b.WriteByte('"')
	}
	if len(e.Children) == 0 && e.Text == "" {
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	esc(b, e.Text)
	for _, c := range e.Children {
		c.writeSub(b, space, client)
	}
	b.WriteString("</")
	b.WriteString(e.XMLName.Local)
	b.WriteByte('>')
}

// limitReader fails a read once more than n bytes were read since the last reset.
type limitReader struct {
	r io.Reader
	n int64
}

var errTooBig = errors.New("xmpp: stanza too large")

func (l *limitReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errTooBig
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// maxStanza bounds one top-level element (plus read-ahead) once the peer
// has authenticated; before that, SetMax lowers it (Config.PreAuthStanza).
const maxStanza = 512 << 10

// Reader reads a stream: its header, then top-level elements.
type Reader struct {
	lim *limitReader
	br  *bufio.Reader
	dec *xml.Decoder
	max int64
}

// NewReader wraps a connection. Call Reset after a stream restart.
func NewReader(r io.Reader) *Reader {
	lim := &limitReader{r: r, n: maxStanza}
	rd := &Reader{lim: lim, br: bufio.NewReaderSize(lim, 4096), max: maxStanza}
	rd.Reset()
	return rd
}

// SetMax bounds each following element at n bytes (0: maxStanza). The
// decoder never reads past the bound, so an oversized element fails with
// errTooBig before more than n bytes of it are parsed.
func (r *Reader) SetMax(n int64) {
	if n <= 0 || n > maxStanza {
		n = maxStanza
	}
	r.max = n
}

// Reset starts a new XML document on the same buffered input (stream restart).
func (r *Reader) Reset() {
	r.dec = xml.NewDecoder(r.br)
	r.dec.Strict = true
}

// ErrStreamEnd is returned when the peer closes its stream.
var ErrStreamEnd = errors.New("xmpp: stream closed")

// Next returns the next top-level element. A stream header comes back as an
// element named stream (namespace nsStream) with no children.
func (r *Reader) Next() (*Element, error) {
	r.lim.n = r.max
	for {
		tok, err := r.dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Space == nsStream && t.Name.Local == "stream" {
				return &Element{XMLName: t.Name, Attr: t.Attr}, nil
			}
			el := &Element{}
			if err := r.dec.DecodeElement(el, &t); err != nil {
				return nil, err
			}
			return el, nil
		case xml.EndElement:
			return nil, ErrStreamEnd
		case xml.CharData:
			if len(strings.TrimSpace(string(t))) > 0 {
				return nil, errors.New("xmpp: text at stream level")
			}
		}
	}
}
