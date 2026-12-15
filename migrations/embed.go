// SPDX-License-Identifier: AGPL-3.0-or-later

// Package migrations embeds the numbered SQL files applied at startup.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
