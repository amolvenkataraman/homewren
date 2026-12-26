// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Dockerfile copies folders one by one, so a new top-level folder with Go
// code breaks "docker compose up" without any other build noticing.
func TestDockerfileCopiesWhatTheBuildNeeds(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	before, after, ok := strings.Cut(string(b), "RUN go mod download")
	if !ok {
		t.Fatal("no go mod download in the Dockerfile")
	}
	stage, _, _ := strings.Cut(after, "RUN CGO_ENABLED=0 go build")
	copied := func(s string) map[string]bool {
		dirs := map[string]bool{}
		for _, m := range regexp.MustCompile(`(?m)^COPY (\S+) \./(\S+)$`).FindAllStringSubmatch(s, -1) {
			if m[1] == m[2] {
				dirs[m[1]] = true
			}
		}
		return dirs
	}
	early, all := copied(before), copied(before+stage)

	// Modules replaced by a folder here are read by go mod download already.
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`=> \./([^/\s]+)`).FindAllStringSubmatch(string(mod), -1) {
		if !early[m[1]] {
			t.Errorf("go.mod uses %s, which the Dockerfile doesn't copy before go mod download", m[1])
		}
	}
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.Dir}}", "./cmd/homewren")
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{}
	for _, dir := range strings.Fields(string(out)) {
		rel, err := filepath.Rel(root, dir)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue // the standard library, a module from the cache
		}
		if top, _, _ := strings.Cut(filepath.ToSlash(rel), "/"); !all[top] && !missing[top] {
			missing[top] = true
			t.Errorf("homewren is built from %s, which the Dockerfile doesn't copy", top)
		}
	}
}
