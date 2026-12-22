// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	old := revision
	defer func() { revision = old }()
	revision = "3f2a9c1e0b7d55aa"
	if v := buildVersion(); !strings.HasPrefix(v, "0.1.0+3f2a9c1e0b7d") {
		t.Fatalf("version %q", v)
	}
}
