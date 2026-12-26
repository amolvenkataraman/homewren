// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"log"
	"runtime/debug"

	"homewren/internal/api"
	"homewren/internal/config"
)

// revision is the build's commit, set with
// -ldflags "-X main.revision=$(git rev-parse --short HEAD)". Without it, the
// Go toolchain's VCS stamp (vcs.revision) is used when present.
var revision string

// buildVersion is the release plus the commit: "0.1.0+3f2a9c1e0b7d" (with
// "-dirty" for a build from uncommitted changes), or the release alone when
// the build carries no revision.
func buildVersion() string {
	rev, dirty := revision, false
	if rev == "" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					rev = s.Value
				case "vcs.modified":
					dirty = s.Value == "true"
				}
			}
		}
	}
	if rev == "" {
		return api.Version
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	v := api.Version + "+" + rev
	if dirty {
		v += "-dirty"
	}
	return v
}

// warnUnknownEnv logs HOMEWREN_* variables homewren doesn't read: usually a typo
// (HOMEWREN_ALLOW_REGISTRATION for HOMEWREN_ALLOW_REGISTER) that would otherwise be
// ignored without a word.
func warnUnknownEnv() {
	for _, k := range config.UnknownEnv() {
		log.Printf("WARNING: %s is not a homewren setting and is ignored (a typo? see docs/03-ARCHITECTURE.md)", k)
	}
}
