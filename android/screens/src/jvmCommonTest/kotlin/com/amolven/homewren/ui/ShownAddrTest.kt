// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import com.amolven.nilaya.ui.NIcons
import kotlin.test.Test
import kotlin.test.assertEquals

/** The line and the badge of a member who is a bridged person, ours or another server's (spec §3.2, §12.8). */
class ShownAddrTest {
    @Test
    fun `only our own domain is dropped`() {
        assertEquals("matrix/bob:matrix.org", shownAddr("matrix/bob:matrix.org@home.example", "home.example"))
        assertEquals("matrix/bob:matrix.org@home.example", shownAddr("matrix/bob:matrix.org@home.example", "other.example"))
        assertEquals("alice@home.example", shownAddr("alice@home.example", "other.example"))
    }

    @Test
    fun `the network has a badge, known or not`() {
        assertEquals(NIcons.NetMatrix, networkIcon("matrix"))
        assertEquals(NIcons.NetBridge, networkIcon("loop"))
        assertEquals(null, networkIcon("hfcp"))
    }
}
