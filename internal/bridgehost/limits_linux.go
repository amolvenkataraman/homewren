// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import "syscall"

// LimitWorker applies the worker's resource limits to itself: a lower CPU
// priority than homewren, and a cap on open files.
func LimitWorker() {
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 5)
	lim := syscall.Rlimit{Cur: 4096, Max: 4096}
	var cur syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &cur) == nil && cur.Max < lim.Max {
		lim = syscall.Rlimit{Cur: cur.Max, Max: cur.Max}
	}
	_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim)
}
