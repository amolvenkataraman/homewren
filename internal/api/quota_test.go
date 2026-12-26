// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"homewren/internal/config"
)

// Fix-soon (upload quota): an account's stored uploads are capped; the same
// file again costs nothing, and other accounts have their own budget.
func TestUploadQuota(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.UploadQuota = 100 })
	alice, bob := e.user("alice"), e.user("bob")
	one, two := bytes.Repeat([]byte("a"), 60), bytes.Repeat([]byte("b"), 60)
	alice.upload(one, "text/plain")
	alice.upload(one, "text/plain") // same bytes: already hers
	res, b := e.raw("POST", "/v1/media", alice.token, bytes.NewReader(two), "text/plain")
	var eb struct{ Error struct{ Code string } }
	json.Unmarshal(b, &eb)
	if res.StatusCode != 413 || eb.Error.Code != "limit.upload_quota" {
		t.Fatalf("over quota: %d %s", res.StatusCode, b)
	}
	bob.upload(two, "text/plain")
	var d struct {
		Limits map[string]int64 `json:"limits"`
	}
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	if d.Limits["upload_quota_bytes"] != 100 {
		t.Fatalf("discovery limits: %v", d.Limits)
	}
}
