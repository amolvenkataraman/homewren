// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package matrix

import (
	"errors"
	"os"
	"syscall"
)

// lockGateway takes the external gateway's own lock, <state>.lock, which it
// holds while it runs, and returns the function that releases it.
func lockGateway(stateFile string) (func(), error) {
	f, err := os.OpenFile(stateFile+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrGatewayRunning
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}
