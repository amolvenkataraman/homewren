// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tlsbind lets an app check where its TLS connection ends (spec
// §5.4, "Detecting TLS termination"). A proxy that terminates TLS (a CDN,
// Cloudflare Tunnel, ngrok's HTTP endpoints) can read every message, and it
// can also rewrite anything the server says, discovery included. So the
// server signs a statement with its long-term Ed25519 key (the federation
// key), which the app pinned out of band or at first contact:
//
//   - tls "server": homewren terminated this TLS connection itself. The
//     statement carries the connection's RFC 9266 channel binding (the TLS
//     1.3 exporter "EXPORTER-Channel-Binding", 32 bytes). The app computes
//     the same value on its side of the connection. Equal values mean one
//     TLS session from the app to homewren: nobody in between decrypted it. A
//     terminating proxy runs two sessions, so the values differ, and it can't
//     re-sign the statement.
//   - tls "proxy": a trusted reverse proxy on the operator's own machine
//     terminated TLS (Caddy). There is no binding; the statement lists the
//     public-key hashes (SPKI, as "sha256/<base64>") of that proxy's
//     certificates. A different key on the app's side means someone else
//     terminated TLS. The same key proves less: the operator may have given
//     the key to a provider.
//   - tls "none": test mode, plain HTTP.
//
// Nothing here makes the connection secure; it only lets the app tell the
// difference and show the right lock.
package tlsbind

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Label and Size are RFC 9266's tls-exporter channel binding.
const (
	Label = "EXPORTER-Channel-Binding"
	Size  = 32
)

// Where TLS ended.
const (
	AtServer = "server"
	AtProxy  = "proxy"
	None     = "none"
)

// Statement is the body of GET /tls-binding.
type Statement struct {
	V           int      `json:"v"`
	Key         string   `json:"key"`         // ed25519:<base64url>, the server's long-term key
	Fingerprint string   `json:"fingerprint"` // as the federation fingerprint (spec §12.2)
	Host        string   `json:"host"`        // the Host the request was sent to
	TLS         string   `json:"tls"`         // server, proxy or none
	Binding     string   `json:"binding,omitempty"`
	SPKI        []string `json:"spki"` // sha256/<base64> of the certificates' public keys
	Time        int64    `json:"time"`
	Sig         string   `json:"sig"`
	// Nonce is the app's own (the nonce parameter), and NonceSig signs it
	// together with the rest: made now, whatever either clock says.
	Nonce    string `json:"nonce,omitempty"`
	NonceSig string `json:"nonce_sig,omitempty"`
}

var b64 = base64.RawURLEncoding

// ValidNonce reports whether a server signs n: 16 to 64 base64url characters.
func ValidNonce(n string) bool {
	return len(n) >= 16 && len(n) <= 64 && strings.Trim(n, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") == ""
}

// Text is what Sig covers, one field per line.
func (s Statement) Text() string { return s.text("HFCP-TLS-v1") }

// NonceText is what NonceSig covers: the same fields and the nonce.
func (s Statement) NonceText() string { return s.text("HFCP-TLS-v2") + "\n" + s.Nonce }

func (s Statement) text(kind string) string {
	pins := append([]string(nil), s.SPKI...)
	sort.Strings(pins)
	join := func(v string) string {
		if v == "" {
			return "-"
		}
		return v
	}
	return strings.Join([]string{kind, strings.ToLower(s.Host), s.TLS, join(s.Binding), join(strings.Join(pins, ",")), strconv.FormatInt(s.Time, 10)}, "\n")
}

// Sign fills in Sig, and NonceSig when there is a nonce.
func (s *Statement) Sign(priv ed25519.PrivateKey) {
	s.Sig = b64.EncodeToString(ed25519.Sign(priv, []byte(s.Text())))
	if s.Nonce != "" {
		s.NonceSig = b64.EncodeToString(ed25519.Sign(priv, []byte(s.NonceText())))
	}
}

// Verify checks Sig against pub (the key the app pinned, never s.Key alone).
func (s Statement) Verify(pub ed25519.PublicKey) bool { return verify(pub, s.Text(), s.Sig) }

// Answers reports whether the statement was signed for this very nonce.
func (s Statement) Answers(pub ed25519.PublicKey, nonce string) bool {
	return nonce != "" && s.Nonce == nonce && verify(pub, s.NonceText(), s.NonceSig)
}

func verify(pub ed25519.PublicKey, text, sig string) bool {
	raw, err := b64.DecodeString(sig)
	return err == nil && len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, []byte(text), raw)
}

// Binding is the RFC 9266 channel binding of a TLS 1.3 connection, or "".
// TLS 1.2 exporters without extended master secret can be shared by two
// sessions (the triple-handshake attack), so only 1.3 counts.
func Binding(cs *tls.ConnectionState) string {
	if cs == nil || cs.Version != tls.VersionTLS13 {
		return ""
	}
	b, err := cs.ExportKeyingMaterial(Label, nil, Size)
	if err != nil {
		return ""
	}
	return b64.EncodeToString(b)
}

// SPKI is a certificate's public-key pin: "sha256/" and the standard base64
// of the SHA-256 of its SubjectPublicKeyInfo (the form OkHttp's pinner uses).
func SPKI(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return "sha256/" + base64.StdEncoding.EncodeToString(h[:])
}

// Result is what an app concludes (the reference for client implementations).
type Result string

const (
	Unchecked  Result = "unchecked"   // no pinned key, or the app can't see its own side (no binding, no leaf): the list decides
	EndToEnd   Result = "end_to_end"  // the binding matches: no third party decrypted this connection
	ProxyPin   Result = "proxy_pin"   // the operator's own proxy's key: consistent, not proof
	Terminated Result = "terminated"  // another TLS session or key, or a statement something in between stripped, broke or replayed (red)
	BadKey     Result = "key_changed" // the statement names another key than the pinned one (red until the person checks)
)

// MaxSkew is how far a statement's time may be from the app's clock when
// nothing better shows that it is fresh (an older server, which ignores the
// nonce).
const MaxSkew = 5 * time.Minute

// Seen is the app's own side of the connection it asked on.
type Seen struct {
	Host    string    // the host (and port) the app sent the request to
	TLS     uint16    // the TLS version it negotiated (tls.VersionTLS13…); 0 for plain HTTP
	Binding string    // its RFC 9266 channel binding, "" when it can't read it
	SPKI    string    // the leaf certificate's pin as it saw it, "" when it can't
	Nonce   string    // the nonce it sent, "" for none
	Now     time.Time // its clock (zero: now)
}

// hostOnly is a Host value without its port, lowercased.
func hostOnly(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	return strings.TrimRight(strings.Trim(h, "[]"), ".")
}

// Check is the app's side: st as received, the key the app pinned, and what
// the app saw on its own connection. Once a key is pinned it fails closed:
// whatever a party in the middle does to the statement (strip or break the
// signature, replay one for another host or from another time, or answer
// "none" or "server" for a connection that doesn't fit) is Terminated.
func Check(st Statement, pinned ed25519.PublicKey, seen Seen) Result {
	if len(pinned) != ed25519.PublicKeySize {
		return Unchecked
	}
	if st.Key != "" && st.Key != "ed25519:"+b64.EncodeToString(pinned) {
		return BadKey
	}
	if st.Sig == "" || !st.Verify(pinned) {
		return Terminated
	}
	now := seen.Now
	if now.IsZero() {
		now = time.Now()
	}
	if hostOnly(st.Host) == "" || hostOnly(st.Host) != hostOnly(seen.Host) {
		return Terminated
	}
	if st.TLS == AtServer && seen.TLS == tls.VersionTLS13 && seen.Binding != "" && st.Binding == seen.Binding {
		// The binding belongs to this one connection, so the statement can't
		// be an old one. A server that lost its clock in a power cut stays
		// reachable.
		return EndToEnd
	}
	d := now.Sub(time.Unix(st.Time, 0))
	if !st.Answers(pinned, seen.Nonce) && (d > MaxSkew || d < -MaxSkew) {
		return Terminated
	}
	switch st.TLS {
	case AtServer:
		// homewren terminates only TLS 1.3, and always binds it.
		if seen.TLS != tls.VersionTLS13 || st.Binding == "" {
			return Terminated
		}
		if seen.Binding == "" {
			return Unchecked
		}
		return Terminated // another session's binding
	case AtProxy:
		if seen.TLS == 0 || len(st.SPKI) == 0 {
			return Terminated // a proxy statement names its key, and the app asked over TLS
		}
		for _, p := range st.SPKI {
			if p == "" {
				return Terminated
			}
		}
		if seen.SPKI == "" {
			return Unchecked
		}
		for _, p := range st.SPKI {
			if p == seen.SPKI {
				return ProxyPin
			}
		}
		return Terminated
	case None:
		if seen.TLS != 0 {
			return Terminated // the app spoke TLS, yet the server got plain HTTP
		}
		return Unchecked
	}
	return Terminated
}

// Pins reads certificate files (PEM) and returns their leaf SPKI pins,
// re-reading a file only when it changes. Missing or bad files are skipped
// (the proxy may not have a certificate yet); errs says why.
type Pins struct {
	mu    sync.Mutex
	cache map[string]pinFile
}

type pinFile struct {
	mod  time.Time
	pin  string
	read time.Time
}

// Of returns the pins of files, sorted.
func (p *Pins) Of(files []string) (pins []string, errs []error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cache == nil {
		p.cache = map[string]pinFile{}
	}
	for _, f := range files {
		c, ok := p.cache[f]
		if !ok || time.Since(c.read) > time.Minute {
			fi, err := os.Stat(f)
			if err != nil {
				errs = append(errs, err)
				delete(p.cache, f)
				continue
			}
			c.read = time.Now()
			if !ok || !fi.ModTime().Equal(c.mod) {
				pin, err := pinOfFile(f)
				if err != nil {
					errs = append(errs, err)
					delete(p.cache, f)
					continue
				}
				c.pin, c.mod = pin, fi.ModTime()
			}
			p.cache[f] = c
		}
		pins = append(pins, c.pin)
	}
	sort.Strings(pins)
	return pins, errs
}

func pinOfFile(f string) (string, error) {
	raw, err := os.ReadFile(f)
	if err != nil {
		return "", err
	}
	for {
		var b *pem.Block
		b, raw = pem.Decode(raw)
		if b == nil {
			return "", errors.New(f + ": no certificate")
		}
		if b.Type == "CERTIFICATE" {
			c, err := x509.ParseCertificate(b.Bytes)
			if err != nil {
				return "", err
			}
			return SPKI(c), nil // the first certificate is the leaf
		}
	}
}
