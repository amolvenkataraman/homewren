// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package bridgehost

import "os/exec"

func setProcAttr(cmd *exec.Cmd) {}
