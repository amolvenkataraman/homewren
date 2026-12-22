// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !unix

package matrix

import "errors"

func lockGateway(string) (func(), error) {
	return nil, errors.New("moving a gateway needs a Unix system: its lock can't be checked here")
}
