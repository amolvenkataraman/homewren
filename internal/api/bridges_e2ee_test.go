// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import "testing"

// TestB14OneCompanyE2EE: a bridge to a network run by one company is amber
// when that network's chats are end-to-end encrypted (the company sees who
// talks to whom, not what is said) and red when they aren't (owner,
// 2026-12-14; spec §5.4, §10.7). A red host beats an amber one.
func TestB14OneCompanyE2EE(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")

	sig := e.registerBridge(alice, map[string]any{"net": "signal", "name": "Signal", "federated": false, "reaches": []string{"chat.signal.org", "cdn.signal.org"}})
	sig.putUser("signal/bob", "Bob", "+15550100")
	if p := sig.portal("direct", "", "alice", "sg-bob", "signal/bob"); p.Security.Level != "middleman" || p.Security.Parties[0].Host != "chat.signal.org" {
		t.Fatalf("end-to-end encrypted platform: %+v", p.Security)
	}

	tg := e.registerBridge(alice, map[string]any{"net": "telegram", "name": "Telegram", "federated": false, "reaches": []string{"api.telegram.org"}})
	tg.putUser("telegram/charlie", "Charlie", "charlie")
	if p := tg.portal("direct", "", "alice", "tg-charlie", "telegram/charlie"); p.Security.Level != "compromised" {
		t.Fatalf("platform without end-to-end encryption: %+v", p.Security)
	}

	// Listing an encrypted host first doesn't hide a red one after it.
	mix := e.registerBridge(alice, map[string]any{"net": "multi", "name": "Multi", "federated": false, "reaches": []string{"signal.org", "whatsapp.net"}})
	mix.putUser("multi/dave", "Dave", "dave")
	if p := mix.portal("direct", "", "alice", "mu-dave", "multi/dave"); p.Security.Level != "compromised" || p.Security.Parties[0].Host != "whatsapp.net" {
		t.Fatalf("red host must win: %+v", p.Security)
	}
}
