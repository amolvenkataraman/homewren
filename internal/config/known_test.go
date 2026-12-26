// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every HOMEWREN_* name in the server's source is in Known, so homewren never warns
// about a variable it reads.
func TestKnownMatchesSource(t *testing.T) {
	re := regexp.MustCompile(`"(HOMEWREN_[A-Z0-9_]+)"`)
	for _, root := range []string{"../../internal", "../../cmd"} {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "known.go") {
				return nil
			}
			b, _ := os.ReadFile(p)
			for _, m := range re.FindAllSubmatch(b, -1) {
				if name := string(m[1]); !slices.Contains(Known, name) {
					t.Errorf("%s reads %s, which isn't in config.Known", p, name)
				}
			}
			return nil
		})
	}
}

func TestUnknownEnv(t *testing.T) {
	t.Setenv("HOMEWREN_ALLOW_REGISTRATION", "true")
	t.Setenv("HOMEWREN_ALLOW_REGISTER", "false")
	got := UnknownEnv()
	if !slices.Contains(got, "HOMEWREN_ALLOW_REGISTRATION") || slices.Contains(got, "HOMEWREN_ALLOW_REGISTER") {
		t.Fatalf("UnknownEnv = %v", got)
	}
}
