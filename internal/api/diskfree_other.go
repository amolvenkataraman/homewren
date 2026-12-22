// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !(linux || darwin || freebsd)

package api

func diskFree(string) (int64, bool) { return 0, false }
