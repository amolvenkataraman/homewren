// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Behind a proxy, every app shows a red lock until HOMEWREN_TLS_PROXY_CERT is set.
// So whoever copies a proxy setup from the docs must copy that line with it.
func TestDocsProxyExamplesNameTheCertificate(t *testing.T) {
	files, _ := filepath.Glob("../../docs/*.md")
	files = append(files, "../../README.md")
	examples := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, block := range strings.Split(string(b), "```") {
			if i%2 == 1 && strings.Contains(block, "HOMEWREN_TRUSTED_PROXIES=") {
				examples++
				if !strings.Contains(block, "HOMEWREN_TLS_PROXY_CERT=") {
					t.Errorf("%s: an example sets HOMEWREN_TRUSTED_PROXIES without HOMEWREN_TLS_PROXY_CERT:%s", f, block)
				}
			}
		}
	}
	if examples == 0 {
		t.Error("no proxy example found")
	}
	if b, _ := os.ReadFile("../../docs/00-HOW-IT-WORKS.md"); !strings.Contains(string(b), "HOMEWREN_TLS_PROXY_CERT") {
		t.Error("docs/00-HOW-IT-WORKS.md doesn't say what makes every lock red behind a proxy")
	}
}
