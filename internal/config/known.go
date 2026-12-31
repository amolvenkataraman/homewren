// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// Known lists every HOMEWREN_* variable homewren reads. A test checks it against the
// source, so a new variable must be added here too. When merging a branch
// that reads new variables, add them here.
var Known = []string{
	"HOMEWREN_ALLOW_REGISTER", "HOMEWREN_AUTH_BURST", "HOMEWREN_BRIDGE_BURST", "HOMEWREN_BRIDGE_RATE",
	"HOMEWREN_CALL_MAX_PARTICIPANTS", "HOMEWREN_CALLS", "HOMEWREN_CORS_ORIGINS", "HOMEWREN_DATA_DIR", "HOMEWREN_DOMAIN",
	"HOMEWREN_FED_CA", "HOMEWREN_FEDERATION", "HOMEWREN_FED_URL", "HOMEWREN_FED_VERIFY_DOMAIN", "HOMEWREN_GROUP_LIMIT",
	"HOMEWREN_LISTEN", "HOMEWREN_LOCAL_CERT", "HOMEWREN_LOCAL_KEY", "HOMEWREN_LOCAL_LISTEN", "HOMEWREN_LOCAL_PROXY", "HOMEWREN_LOCAL_URLS", "HOMEWREN_LOCAL_VPN",
	"HOMEWREN_MEDIA_IPS", "HOMEWREN_MEDIA_MAX_SESSIONS", "HOMEWREN_MEDIA_TCP", "HOMEWREN_MEDIA_UDP",
	"HOMEWREN_PUBLIC_URL", "HOMEWREN_PUSH_ALLOW_PRIVATE", "HOMEWREN_PUSH_HOSTS", "HOMEWREN_PUSH_SUBJECT", "HOMEWREN_SEARCH_INDEX", "HOMEWREN_SPEECH_MODEL",
	"HOMEWREN_TLS_CERT", "HOMEWREN_TLS_KEY", "HOMEWREN_TLS_PROXY_CERT", "HOMEWREN_TRUSTED_PROXIES", "HOMEWREN_UPLOAD_MAX",
	"HOMEWREN_UPLOAD_QUOTA",
	"HOMEWREN_XMPP", "HOMEWREN_XMPP_ADDR", "HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS", "HOMEWREN_XMPP_COMPONENT_LAN",
	"HOMEWREN_XMPP_COMPONENT_LISTEN", "HOMEWREN_XMPP_DOMAIN", "HOMEWREN_XMPP_S2S_ADDR", "HOMEWREN_XMPP_S2S_TLS_ADDR",
	"HOMEWREN_XMPP_TLS_ADDR",
	// Read only to refuse them with a helpful message (calls no longer use LiveKit).
	"HOMEWREN_LIVEKIT_API_KEY", "HOMEWREN_LIVEKIT_API_SECRET", "HOMEWREN_LIVEKIT_API_URL", "HOMEWREN_LIVEKIT_URL",
	// homewren bridge matrix (an external run of the built-in Matrix bridge): its token.
	"HOMEWREN_BRIDGE_TOKEN", "HOMEWREN_BRIDGE_WORKER",
	// homewren bridge-import matrix: the external gateway's crypto database URL.
	"HOMEWREN_IMPORT_CRYPTO_DB",
}

// OldEnv refuses to go on while a setting still has the name it had before
// this server was called Homewren (HCP_TLS_CERT): ignored, it would leave the
// server without its certificate or its limits. Other programs' HCP_*
// variables are none of ours.
func OldEnv() error {
	var old []string
	for _, k := range Known {
		was := "HCP_" + strings.TrimPrefix(k, "HOMEWREN_")
		if os.Getenv(was) != "" {
			old = append(old, was+" is now "+k)
		}
	}
	if len(old) == 0 {
		return nil
	}
	sort.Strings(old)
	return fmt.Errorf("settings have new names; rename them and start again:\n  %s", strings.Join(old, "\n  "))
}

// UnknownEnv returns the HOMEWREN_* variables in the environment that homewren
// doesn't read, sorted: usually a typo (HOMEWREN_ALLOW_REGISTRATION), which would
// otherwise be ignored without a word.
func UnknownEnv() []string {
	known := map[string]bool{}
	for _, k := range Known {
		known[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "HOMEWREN_") && !known[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
