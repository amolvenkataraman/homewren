// SPDX-License-Identifier: AGPL-3.0-or-later

package speech

import "golang.org/x/sys/cpu"

//go:noescape
func dot4avx(a, b *float32, stride, n int, out *[4]float32)

var fast = cpu.X86.HasAVX2 && cpu.X86.HasFMA

// dot4 multiplies a with four rows of b. len(a) is a multiple of 16.
func dot4(a, b []float32, stride int, out *[4]float32) {
	if fast && len(a) > 0 && len(a)%16 == 0 {
		_ = b[3*stride+len(a)-1]
		dot4avx(&a[0], &b[0], stride, len(a), out)
		return
	}
	dot4Go(a, b, stride, out)
}
