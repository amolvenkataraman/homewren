// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config reads server settings from the environment.
package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"homewren/internal/localaccess"
)

type Config struct {
	DatabaseURL    string
	Domain         string
	Listen         string
	DataDir        string
	PublicURL      string
	AllowRegister  bool
	GroupLimit     int
	UploadMax      int64
	SpeechModel    string         // HOMEWREN_SPEECH_MODEL: folder of a Whisper model that writes down voicemails (internal/speech); "" = off
	SearchIndex    bool           // HOMEWREN_SEARCH_INDEX: on = full GIN + message_words indexing; off (default) = lean DB without search indexes
	UploadQuota    int64          // HOMEWREN_UPLOAD_QUOTA: bytes of files one account may hold (default 2 GiB; 0 = no cap)
	AuthBurst      int            // login/register attempts per client address before rate limiting (refills one per 6 s)
	CORSOrigins    []string       // web client origins allowed to call the API; "*" allows any (safe: auth is bearer tokens, no cookies)
	TLSCert        string         // PEM certificate chain: serve TLS directly
	TrustedProxies []netip.Prefix // reverse proxies allowed to report the client's scheme and address
	TLSKey         string         // PEM private key
	// TLSProxyCerts: certificate files of a local reverse proxy that
	// terminates TLS for homewren (Caddy in compose), comma-separated. homewren
	// publishes their public-key hashes in GET /tls-binding so apps can tell
	// that proxy apart from a third party that decrypts (spec §5.4).
	TLSProxyCerts []string
	// Local access (spec §4.1): homewren's own TLS listener for the LAN and VPN,
	// beside the public one, and the local IP addresses where the public
	// name's proxy answers. See internal/localaccess.
	LocalListen         string
	LocalURLs           []string
	LocalCert, LocalKey string
	LocalProxy          []string
	LocalVPNOwn         bool // HOMEWREN_LOCAL_VPN=own
	Insecure            bool // plain HTTP; only from the -insecure-plaintext-for-testing flag, never from the environment

	PushHosts        string // the operator's own UnifiedPush distributor(s), host or host:port, comma-separated; empty = Push profile off
	PushAllowPrivate bool   // allow push endpoints on private addresses (a self-hosted push service at home)
	PushSubject      string // VAPID "sub": a mailto: or https: contact for push services; default PublicURL

	// Calls profile (spec §6.9): homewren is its own media server (internal/sfu).
	// On unless HOMEWREN_CALLS=off. Media uses one UDP port for every call
	// (HOMEWREN_MEDIA_UDP, :7882) and optionally ICE over TCP (HOMEWREN_MEDIA_TCP,
	// :7881, "off" to disable). There is no STUN, so the addresses clients
	// reach media at are configured (HOMEWREN_MEDIA_IPS: LAN, WireGuard, public),
	// defaulting to this machine's interface addresses.
	Calls    bool
	MediaUDP string
	MediaTCP string
	MediaIPs []string
	// Media limits: sessions in one call (HOMEWREN_CALL_MAX_PARTICIPANTS, 12)
	// and on the server (HOMEWREN_MEDIA_MAX_SESSIONS, 64).
	CallMaxParticipants int
	MediaMaxSessions    int

	// XMPP front door (spec §14): on with HOMEWREN_XMPP=on and a domain.
	XMPP        bool
	XMPPDomain  string // JIDs are user@XMPPDomain; default Domain
	XMPPAddr    string // client port with STARTTLS; "" = off
	XMPPTLSAddr string // direct TLS port (XEP-0368); "" = off
	// XMPP server to server (spec §14.10): on when HOMEWREN_FEDERATION is open or both.
	XMPPS2S        bool
	XMPPS2SAddr    string // server port with STARTTLS (HOMEWREN_XMPP_S2S_ADDR, :5269); "" = off
	XMPPS2STLSAddr string // direct TLS server port (HOMEWREN_XMPP_S2S_TLS_ADDR, :5270); "" = off
	// XMPP components (XEP-0114, spec §14.13): gateways registered as
	// bridges. Off unless HOMEWREN_XMPP_COMPONENT_LISTEN is set, and then only on
	// the loopback or a LAN address unless HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS=on.
	XMPPComponentAddr       string
	XMPPComponentLAN        bool // HOMEWREN_XMPP_COMPONENT_LAN: a LAN address too, not only the loopback
	XMPPComponentAnyAddress bool

	// Call timing, not from the environment (tests shorten them). Zero means the default.
	CallSweep       time.Duration // how often live calls are checked for deadlines and members (1 s)
	CallRingTimeout time.Duration // unanswered calls end as missed after this (45 s)
	CallEmptyGrace  time.Duration // a call that had participants ends after its room is empty this long (10 s)

	// Federation profile (spec §12), server to server. Needs a domain.
	Federation      string // HOMEWREN_FEDERATION: off (default) | closed (paired servers) | open (any HFCP server, by domain) | both
	FedURL          string // HOMEWREN_FED_URL: this server's API base as peers reach it (may be a VPN address); default PublicURL + "/v1"
	FedCA           string // HOMEWREN_FED_CA: PEM file of extra roots trusted for peers' TLS (self-signed or private CA peers)
	FedVerifyDomain bool   // HOMEWREN_FED_VERIFY_DOMAIN: at pairing, also check the peer's key at https://<domain>/.well-known/hfcp

	// Bridges profile (spec §10): each bridge's request budget, a token
	// bucket of BridgeBurst requests refilled at BridgeRate a second
	// (HOMEWREN_BRIDGE_BURST, HOMEWREN_BRIDGE_RATE). Zero means the default (300, 50).
	BridgeBurst int
	BridgeRate  float64
}

// DefaultUploadQuota is HOMEWREN_UPLOAD_QUOTA's default: 2 GiB per account.
const DefaultUploadQuota = 2 << 30

// Call timing defaults.
const (
	DefaultCallSweep       = time.Second
	DefaultCallRingTimeout = 45 * time.Second
	DefaultCallEmptyGrace  = 10 * time.Second
)

// OnlyThisMachine: nobody else can reach the server, because both its public
// URL and the address it listens on are this machine's own. Only then may the
// first person to sign up become the admin.
func (c Config) OnlyThisMachine() bool {
	host, _, err := net.SplitHostPort(c.Listen)
	return err == nil && Loopback(host) && LoopbackURL(c.PublicURL)
}

// Loopback reports whether a host is localhost or a loopback address.
func Loopback(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.Unmap().IsLoopback()
}

// LoopbackURL reports whether a URL's host is this machine's own.
func LoopbackURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && Loopback(p.Hostname())
}

// CallsEnabled reports whether the Calls profile is on.
func (c Config) CallsEnabled() bool { return c.Calls }

// FromEnv reads the HOMEWREN_* variables (see docs/03-ARCHITECTURE.md). insecure
// comes from the command-line flag: it is deliberately not an env variable,
// so plaintext can't be left switched on in a config file by accident.
func FromEnv(insecure bool) (Config, error) {
	c := Config{
		Insecure:      insecure,
		TLSCert:       os.Getenv("HOMEWREN_TLS_CERT"),
		TLSKey:        os.Getenv("HOMEWREN_TLS_KEY"),
		TLSProxyCerts: splitList(os.Getenv("HOMEWREN_TLS_PROXY_CERT")),
		DatabaseURL:   os.Getenv("DATABASE_URL"),
		Domain:        strings.ToLower(os.Getenv("HOMEWREN_DOMAIN")), // optional: empty = fully local server
		Listen:        env("HOMEWREN_LISTEN", ":8443"),
		DataDir:       env("HOMEWREN_DATA_DIR", "./data"),
		PublicURL:     strings.TrimRight(os.Getenv("HOMEWREN_PUBLIC_URL"), "/"),
		AllowRegister: false, // closed unless HOMEWREN_ALLOW_REGISTER=true (cmd/homewren refuses it on a public URL otherwise)
		GroupLimit:    50,
		UploadMax:     26214400,
		UploadQuota:   DefaultUploadQuota,
		AuthBurst:     10,
		CORSOrigins:   []string{"*"},
	}
	if c.Insecure && os.Getenv("HOMEWREN_LISTEN") == "" {
		// Plain HTTP listens on the loopback only, unless HOMEWREN_LISTEN says
		// otherwise on purpose (a LAN test setup sets HOMEWREN_LISTEN=0.0.0.0:8080).
		c.Listen = "127.0.0.1:8443"
	}
	if v := os.Getenv("HOMEWREN_CORS_ORIGINS"); v != "" {
		c.CORSOrigins = nil
		for _, o := range strings.Split(v, ",") {
			if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
				c.CORSOrigins = append(c.CORSOrigins, o)
			}
		}
	}
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is required")
	}
	if v := os.Getenv("HOMEWREN_TRUSTED_PROXIES"); v != "" {
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if !strings.Contains(p, "/") {
				a, err := netip.ParseAddr(p)
				if err != nil {
					return c, fmt.Errorf("HOMEWREN_TRUSTED_PROXIES: %w", err)
				}
				p = netip.PrefixFrom(a, a.BitLen()).String()
			}
			pr, err := netip.ParsePrefix(p)
			if err != nil {
				return c, fmt.Errorf("HOMEWREN_TRUSTED_PROXIES: %w", err)
			}
			c.TrustedProxies = append(c.TrustedProxies, pr.Masked())
		}
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return c, fmt.Errorf("set both HOMEWREN_TLS_CERT and HOMEWREN_TLS_KEY, or neither")
	}
	if !c.Insecure && c.TLSCert == "" && len(c.TrustedProxies) == 0 {
		return c, fmt.Errorf("encryption is required: set HOMEWREN_TLS_CERT and HOMEWREN_TLS_KEY to serve TLS, or HOMEWREN_TRUSTED_PROXIES for a reverse proxy that terminates TLS (for local testing only, start with -insecure-plaintext-for-testing)")
	}
	if !c.Insecure && c.TLSCert == "" && os.Getenv("HOMEWREN_PUBLIC_URL") == "" {
		return c, fmt.Errorf("behind a reverse proxy, set HOMEWREN_PUBLIC_URL to the https:// address clients use")
	}
	if c.PublicURL == "" {
		scheme := "https"
		if c.Insecure {
			scheme = "http"
		}
		port := c.Listen[strings.LastIndexByte(c.Listen, ':')+1:]
		c.PublicURL = scheme + "://localhost:" + port
	}
	if !c.Insecure && !strings.HasPrefix(c.PublicURL, "https://") {
		return c, fmt.Errorf("HOMEWREN_PUBLIC_URL must be https:// (the server only serves TLS)")
	}
	var err error
	if v := os.Getenv("HOMEWREN_SEARCH_INDEX"); v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "on", "true", "1", "yes":
			c.SearchIndex = true
		case "off", "false", "0", "no":
			c.SearchIndex = false
		default:
			return c, fmt.Errorf("HOMEWREN_SEARCH_INDEX must be on or off")
		}
	}
	if v := os.Getenv("HOMEWREN_ALLOW_REGISTER"); v != "" {
		if c.AllowRegister, err = strconv.ParseBool(v); err != nil {
			return c, fmt.Errorf("HOMEWREN_ALLOW_REGISTER: %w", err)
		}
	}
	if v := os.Getenv("HOMEWREN_GROUP_LIMIT"); v != "" {
		if c.GroupLimit, err = strconv.Atoi(v); err != nil || c.GroupLimit < 2 {
			return c, fmt.Errorf("HOMEWREN_GROUP_LIMIT must be an integer >= 2")
		}
	}
	if v := os.Getenv("HOMEWREN_PUSH_ALLOW_PRIVATE"); v != "" {
		if c.PushAllowPrivate, err = strconv.ParseBool(v); err != nil {
			return c, fmt.Errorf("HOMEWREN_PUSH_ALLOW_PRIVATE: %w", err)
		}
	}
	c.PushSubject = env("HOMEWREN_PUSH_SUBJECT", c.PublicURL)
	c.PushHosts = os.Getenv("HOMEWREN_PUSH_HOSTS")
	if err := c.localFromEnv(); err != nil {
		return c, err
	}
	if err := c.fedFromEnv(); err != nil {
		return c, err
	}
	if err := c.callsFromEnv(); err != nil {
		return c, err
	}
	if err := c.xmppFromEnv(); err != nil {
		return c, err
	}
	if err := c.componentFromEnv(); err != nil {
		return c, err
	}
	if v := os.Getenv("HOMEWREN_AUTH_BURST"); v != "" {
		if c.AuthBurst, err = strconv.Atoi(v); err != nil || c.AuthBurst < 1 {
			return c, fmt.Errorf("HOMEWREN_AUTH_BURST must be a positive integer")
		}
	}
	if v := os.Getenv("HOMEWREN_UPLOAD_MAX"); v != "" {
		if c.UploadMax, err = strconv.ParseInt(v, 10, 64); err != nil || c.UploadMax < 1 {
			return c, fmt.Errorf("HOMEWREN_UPLOAD_MAX must be a positive integer")
		}
	}
	if c.SpeechModel = os.Getenv("HOMEWREN_SPEECH_MODEL"); c.SpeechModel != "" {
		if st, err := os.Stat(c.SpeechModel); err != nil || !st.IsDir() {
			return c, fmt.Errorf("HOMEWREN_SPEECH_MODEL must be a folder with a speech model (docs/03-ARCHITECTURE.md): %q isn't one", c.SpeechModel)
		}
	}
	if v := os.Getenv("HOMEWREN_UPLOAD_QUOTA"); v != "" {
		if c.UploadQuota, err = strconv.ParseInt(v, 10, 64); err != nil || c.UploadQuota < 0 {
			return c, fmt.Errorf("HOMEWREN_UPLOAD_QUOTA must be a number of bytes (0: no cap)")
		}
	}
	if v := os.Getenv("HOMEWREN_BRIDGE_BURST"); v != "" {
		if c.BridgeBurst, err = strconv.Atoi(v); err != nil || c.BridgeBurst < 1 {
			return c, fmt.Errorf("HOMEWREN_BRIDGE_BURST must be a positive integer")
		}
	}
	if v := os.Getenv("HOMEWREN_BRIDGE_RATE"); v != "" {
		if c.BridgeRate, err = strconv.ParseFloat(v, 64); err != nil || c.BridgeRate <= 0 {
			return c, fmt.Errorf("HOMEWREN_BRIDGE_RATE must be a positive number")
		}
	}
	return c, nil
}

// localFromEnv reads the local access settings (see Config.LocalListen).
func (c *Config) localFromEnv() error {
	c.LocalListen = strings.TrimSpace(os.Getenv("HOMEWREN_LOCAL_LISTEN"))
	if strings.EqualFold(c.LocalListen, "off") {
		c.LocalListen = ""
	}
	c.LocalCert, c.LocalKey = os.Getenv("HOMEWREN_LOCAL_CERT"), os.Getenv("HOMEWREN_LOCAL_KEY")
	if (c.LocalCert == "") != (c.LocalKey == "") {
		return fmt.Errorf("set both HOMEWREN_LOCAL_CERT and HOMEWREN_LOCAL_KEY, or neither (homewren then makes its own)")
	}
	urls := splitList(os.Getenv("HOMEWREN_LOCAL_URLS"))
	if c.LocalListen == "" {
		if c.LocalCert != "" || len(urls) > 0 {
			return fmt.Errorf("HOMEWREN_LOCAL_CERT and HOMEWREN_LOCAL_URLS need HOMEWREN_LOCAL_LISTEN (such as :8443)")
		}
	} else {
		host, port, err := net.SplitHostPort(c.LocalListen)
		if err != nil || port == "" || port == "0" {
			return fmt.Errorf("HOMEWREN_LOCAL_LISTEN must be :port or address:port, such as :8443")
		}
		if h, p, err := net.SplitHostPort(c.Listen); err == nil && p == port && (h == host || h == "" || host == "" || h == "0.0.0.0" || host == "0.0.0.0" || h == "[::]" || host == "[::]") {
			return fmt.Errorf("HOMEWREN_LOCAL_LISTEN and HOMEWREN_LISTEN are both on port %s: give one of them another port", port)
		}
		for _, u := range urls {
			o, err := localaccess.ParseOrigin(u, port)
			if err != nil {
				return fmt.Errorf("HOMEWREN_LOCAL_URLS: %w", err)
			}
			c.LocalURLs = append(c.LocalURLs, o)
		}
	}
	switch v := strings.ToLower(strings.TrimSpace(os.Getenv("HOMEWREN_LOCAL_VPN"))); v {
	case "":
	case "own":
		c.LocalVPNOwn = true
	default:
		return fmt.Errorf("HOMEWREN_LOCAL_VPN: %q: the only value is own (you run the VPN behind this server's 100.64.x to 100.127.x addresses yourself, no company does)", v)
	}
	for _, v := range splitList(os.Getenv("HOMEWREN_LOCAL_PROXY")) {
		v = strings.ToLower(v)
		if v != "auto" {
			ip, err := netip.ParseAddr(v)
			if err != nil {
				ap, err := netip.ParseAddrPort(v)
				if err != nil || ap.Port() == 0 {
					return fmt.Errorf("HOMEWREN_LOCAL_PROXY: %q must be an IP address, ip:port or auto", v)
				}
				ip = ap.Addr()
			}
			if ip.IsUnspecified() || ip.IsMulticast() || ip.Zone() != "" {
				return fmt.Errorf("HOMEWREN_LOCAL_PROXY: %q isn't an address phones can connect to", v)
			}
		}
		c.LocalProxy = append(c.LocalProxy, v)
	}
	if len(c.LocalProxy) > 0 && !strings.HasPrefix(c.PublicURL, "https://") {
		return fmt.Errorf("HOMEWREN_LOCAL_PROXY needs HOMEWREN_PUBLIC_URL: it is where the public name's own proxy answers on your network")
	}
	return nil
}

// callsFromEnv reads the Calls profile settings (see Config.Calls).
func (c *Config) callsFromEnv() error {
	for _, v := range []string{"HOMEWREN_LIVEKIT_URL", "HOMEWREN_LIVEKIT_API_URL", "HOMEWREN_LIVEKIT_API_KEY", "HOMEWREN_LIVEKIT_API_SECRET"} {
		if os.Getenv(v) != "" {
			return fmt.Errorf("%s: calls no longer use LiveKit; homewren is its own media server (HOMEWREN_MEDIA_UDP, HOMEWREN_MEDIA_TCP, HOMEWREN_MEDIA_IPS)", v)
		}
	}
	switch v := strings.ToLower(os.Getenv("HOMEWREN_CALLS")); v {
	case "", "on", "true", "1":
		c.Calls = true
	case "off", "false", "0":
		c.Calls = false
		return nil
	default:
		return fmt.Errorf("HOMEWREN_CALLS must be on or off")
	}
	c.MediaUDP = env("HOMEWREN_MEDIA_UDP", ":7882")
	c.MediaTCP = env("HOMEWREN_MEDIA_TCP", ":7881")
	if strings.EqualFold(c.MediaTCP, "off") {
		c.MediaTCP = ""
	}
	for _, a := range []string{c.MediaUDP, c.MediaTCP} {
		if a == "" {
			continue
		}
		if _, port, err := net.SplitHostPort(a); err != nil || port == "" {
			return fmt.Errorf("media address %q must be host:port or :port", a)
		}
	}
	for _, ip := range splitList(os.Getenv("HOMEWREN_MEDIA_IPS")) {
		if p := net.ParseIP(ip); p == nil || p.IsUnspecified() || p.IsMulticast() {
			return fmt.Errorf("HOMEWREN_MEDIA_IPS: %q is not a usable IP address", ip)
		}
		c.MediaIPs = append(c.MediaIPs, ip)
	}
	for name, dst := range map[string]*int{"HOMEWREN_CALL_MAX_PARTICIPANTS": &c.CallMaxParticipants, "HOMEWREN_MEDIA_MAX_SESSIONS": &c.MediaMaxSessions} {
		if v := os.Getenv(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 2 {
				return fmt.Errorf("%s must be a number of at least 2", name)
			}
			*dst = n
		}
	}
	return nil
}

// xmppFromEnv reads the XMPP settings. XMPP needs a domain for JIDs and,
// outside test mode, the server's own TLS certificate (XMPP clients connect
// with TLS directly; an HTTP reverse proxy can't carry them).
func (c *Config) xmppFromEnv() error {
	switch v := strings.ToLower(os.Getenv("HOMEWREN_XMPP")); v {
	case "", "off", "false", "0":
		return nil
	case "on", "true", "1":
		c.XMPP = true
	default:
		return fmt.Errorf("HOMEWREN_XMPP must be on or off")
	}
	c.XMPPDomain = strings.ToLower(env("HOMEWREN_XMPP_DOMAIN", c.Domain))
	if c.XMPPDomain == "" {
		return fmt.Errorf("HOMEWREN_XMPP=on needs a domain for addresses (user@domain): set HOMEWREN_DOMAIN or HOMEWREN_XMPP_DOMAIN")
	}
	if c.TLSCert == "" && !c.Insecure {
		return fmt.Errorf("HOMEWREN_XMPP=on needs HOMEWREN_TLS_CERT and HOMEWREN_TLS_KEY: XMPP clients connect with TLS to homewren itself")
	}
	c.XMPPAddr = env("HOMEWREN_XMPP_ADDR", ":5222")
	c.XMPPTLSAddr = env("HOMEWREN_XMPP_TLS_ADDR", ":5223")
	if c.XMPPAddr == "off" {
		c.XMPPAddr = ""
	}
	if c.XMPPTLSAddr == "off" {
		c.XMPPTLSAddr = ""
	}
	if c.XMPPAddr == "" && c.XMPPTLSAddr == "" {
		return fmt.Errorf("HOMEWREN_XMPP=on but both HOMEWREN_XMPP_ADDR and HOMEWREN_XMPP_TLS_ADDR are off")
	}
	// Other XMPP servers: only when the server federates openly.
	if c.Federation == "open" || c.Federation == "both" {
		c.XMPPS2SAddr = env("HOMEWREN_XMPP_S2S_ADDR", ":5269")
		c.XMPPS2STLSAddr = env("HOMEWREN_XMPP_S2S_TLS_ADDR", ":5270")
		if c.XMPPS2SAddr == "off" {
			c.XMPPS2SAddr = ""
		}
		if c.XMPPS2STLSAddr == "off" {
			c.XMPPS2STLSAddr = ""
		}
		c.XMPPS2S = c.XMPPS2SAddr != "" || c.XMPPS2STLSAddr != ""
		if c.XMPPS2S && c.TLSCert == "" {
			return fmt.Errorf("XMPP server-to-server (HOMEWREN_FEDERATION=%s) needs HOMEWREN_TLS_CERT and HOMEWREN_TLS_KEY: servers always talk over TLS", c.Federation)
		}
	}
	return nil
}

// componentFromEnv reads the component port (spec §14.13). XEP-0114
// streams are plaintext, so the port is off by default and binds only to
// the loopback; a private (LAN) address only with HOMEWREN_XMPP_COMPONENT_LAN=on,
// and anything else only with HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS=on.
func (c *Config) componentFromEnv() error {
	addr := strings.TrimSpace(os.Getenv("HOMEWREN_XMPP_COMPONENT_LISTEN"))
	if addr == "" || addr == "off" {
		return nil
	}
	if !c.XMPP {
		return fmt.Errorf("HOMEWREN_XMPP_COMPONENT_LISTEN needs HOMEWREN_XMPP=on: components are XMPP gateways")
	}
	switch strings.ToLower(os.Getenv("HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS")) {
	case "", "off", "false", "0":
	case "on", "true", "1":
		c.XMPPComponentAnyAddress = true
	default:
		return fmt.Errorf("HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS must be on or off")
	}
	switch strings.ToLower(os.Getenv("HOMEWREN_XMPP_COMPONENT_LAN")) {
	case "", "off", "false", "0":
	case "on", "true", "1":
		c.XMPPComponentLAN = true
	default:
		return fmt.Errorf("HOMEWREN_XMPP_COMPONENT_LAN must be on or off")
	}
	host, port, err := splitHostPort(addr)
	if err != nil || port == "" {
		return fmt.Errorf("HOMEWREN_XMPP_COMPONENT_LISTEN must be host:port, such as 127.0.0.1:5347")
	}
	switch {
	case c.XMPPComponentAnyAddress, loopback(host):
	case c.XMPPComponentLAN && localOrLAN(host):
	case localOrLAN(host):
		return fmt.Errorf("HOMEWREN_XMPP_COMPONENT_LISTEN is a LAN address: component streams (XEP-0114) are not encrypted, so anyone on the LAN could read them. Use the loopback (127.0.0.1:5347), or set HOMEWREN_XMPP_COMPONENT_LAN=on to accept that")
	default:
		return fmt.Errorf("HOMEWREN_XMPP_COMPONENT_LISTEN must be the loopback (127.0.0.1:5347): component streams (XEP-0114) are not encrypted. HOMEWREN_XMPP_COMPONENT_LAN=on allows a LAN address, HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS=on any")
	}
	c.XMPPComponentAddr = addr
	return nil
}

func splitHostPort(a string) (string, string, error) {
	i := strings.LastIndexByte(a, ':')
	if i < 0 {
		return "", "", fmt.Errorf("no port")
	}
	return strings.Trim(a[:i], "[]"), a[i+1:], nil
}

// loopback: localhost or a loopback address.
func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// localOrLAN: localhost, a loopback address or a private one. An empty
// host (every interface) is neither.
func localOrLAN(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// fedFromEnv reads the Federation settings. Server-to-server traffic is
// always TLS, even when clients use the test mode.
func (c *Config) fedFromEnv() error {
	c.Federation = strings.ToLower(env("HOMEWREN_FEDERATION", "off"))
	switch c.Federation {
	case "off", "closed", "open", "both":
	default:
		return fmt.Errorf("HOMEWREN_FEDERATION must be off, closed, open or both")
	}
	c.FedURL = strings.TrimRight(os.Getenv("HOMEWREN_FED_URL"), "/")
	c.FedCA = os.Getenv("HOMEWREN_FED_CA")
	if v := os.Getenv("HOMEWREN_FED_VERIFY_DOMAIN"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("HOMEWREN_FED_VERIFY_DOMAIN: %w", err)
		}
		c.FedVerifyDomain = b
	}
	if c.Federation == "off" {
		return nil
	}
	if c.Domain == "" {
		return fmt.Errorf("HOMEWREN_FEDERATION=%s needs a server domain (HOMEWREN_DOMAIN)", c.Federation)
	}
	u := c.FedURL
	if u == "" {
		u = c.PublicURL + "/v1"
	}
	if !strings.HasPrefix(u, "https://") {
		return fmt.Errorf("federation runs only over TLS: set HOMEWREN_FED_URL (or HOMEWREN_PUBLIC_URL) to an https:// address")
	}
	return nil
}

// splitList reads a comma-separated list, dropping blanks.
func splitList(v string) []string {
	var out []string
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}
