// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux || darwin || freebsd

package api

import "syscall"

// diskFree is how many bytes this process may still write under dir.
func diskFree(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}
