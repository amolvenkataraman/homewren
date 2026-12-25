// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !amd64

package speech

const fast = false

func dot4(a, b []float32, stride int, out *[4]float32) { dot4Go(a, b, stride, out) }
