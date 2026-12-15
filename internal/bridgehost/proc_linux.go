// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"os/exec"
	"syscall"
)

// setProcAttr ties the worker to hcpd: it is killed if hcpd dies, and runs
// in its own process group.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Setpgid: true}
}
