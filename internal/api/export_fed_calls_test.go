// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import "time"

// ShortFedCallWaits makes a lost host noticed quickly.
func ShortFedCallWaits() (restore func()) {
	linkGiveUp.Store(int64(2 * time.Second))
	replicaAsk.Store(int64(100 * time.Millisecond))
	replicaHostGone.Store(int64(time.Second))
	return func() {
		linkGiveUp.Store(int64(30 * time.Second))
		replicaAsk.Store(int64(10 * time.Second))
		replicaHostGone.Store(int64(90 * time.Second))
	}
}
