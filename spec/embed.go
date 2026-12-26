// SPDX-License-Identifier: MIT

// Package spec embeds the machine-readable parts of the HFCP spec that the
// reference server enforces, so the server and the published spec can't drift.
package spec

import _ "embed"

// ThirdPartyHosts is third-party-hosts.json (spec §5.4).
//
//go:embed third-party-hosts.json
var ThirdPartyHosts []byte
