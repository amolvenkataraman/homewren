// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import "time"

// ShortFedCallWaits makes a lost host noticed quickly.
func ShortFedCallWaits() (restore func()) {
	a, b, c := linkGiveUp, replicaAsk, replicaHostGone
	linkGiveUp, replicaAsk, replicaHostGone = 2*time.Second, 100*time.Millisecond, time.Second
	return func() { linkGiveUp, replicaAsk, replicaHostGone = a, b, c }
}
