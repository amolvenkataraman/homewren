// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"os"
	"sort"
	"strings"
)

// Known lists every HCP_* variable hcpd reads. A test checks it against the
// source, so a new variable must be added here too. When merging a branch
// that reads new variables, add them here.
var Known = []string{
	"HCP_ALLOW_REGISTER", "HCP_AUTH_BURST", "HCP_BRIDGE_BURST", "HCP_BRIDGE_RATE",
	"HCP_CALL_MAX_PARTICIPANTS", "HCP_CALLS", "HCP_CORS_ORIGINS", "HCP_DATA_DIR", "HCP_DOMAIN",
	"HCP_FED_CA", "HCP_FEDERATION", "HCP_FED_URL", "HCP_FED_VERIFY_DOMAIN", "HCP_GROUP_LIMIT",
	"HCP_LISTEN", "HCP_LOCAL_CERT", "HCP_LOCAL_KEY", "HCP_LOCAL_LISTEN", "HCP_LOCAL_PROXY", "HCP_LOCAL_URLS", "HCP_LOCAL_VPN",
	"HCP_MEDIA_IPS", "HCP_MEDIA_MAX_SESSIONS", "HCP_MEDIA_TCP", "HCP_MEDIA_UDP",
	"HCP_PUBLIC_URL", "HCP_PUSH_ALLOW_PRIVATE", "HCP_PUSH_HOSTS", "HCP_PUSH_SUBJECT", "HCP_SPEECH_MODEL",
	"HCP_TLS_CERT", "HCP_TLS_KEY", "HCP_TLS_PROXY_CERT", "HCP_TRUSTED_PROXIES", "HCP_UPLOAD_MAX",
	"HCP_UPLOAD_QUOTA",
	"HCP_XMPP", "HCP_XMPP_ADDR", "HCP_XMPP_COMPONENT_ANY_ADDRESS", "HCP_XMPP_COMPONENT_LAN",
	"HCP_XMPP_COMPONENT_LISTEN", "HCP_XMPP_DOMAIN", "HCP_XMPP_S2S_ADDR", "HCP_XMPP_S2S_TLS_ADDR",
	"HCP_XMPP_TLS_ADDR",
	// Read only to refuse them with a helpful message (calls no longer use LiveKit).
	"HCP_LIVEKIT_API_KEY", "HCP_LIVEKIT_API_SECRET", "HCP_LIVEKIT_API_URL", "HCP_LIVEKIT_URL",
	// hcpd bridge matrix (an external run of the built-in Matrix bridge): its token.
	"HCP_BRIDGE_TOKEN",
	// hcpd bridge-import matrix: the external gateway's crypto database URL.
	"HCP_IMPORT_CRYPTO_DB",
}

// UnknownEnv returns the HCP_* variables in the environment that hcpd
// doesn't read, sorted: usually a typo (HCP_ALLOW_REGISTRATION), which would
// otherwise be ignored without a word.
func UnknownEnv() []string {
	known := map[string]bool{}
	for _, k := range Known {
		known[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "HCP_") && !known[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
