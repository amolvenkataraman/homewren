// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.runtime.saveable.SaverScope
import kotlin.test.Test
import kotlin.test.assertEquals

/** What is being written comes back as what it was when Android makes the screen again. */
class ComposeModeTest {
    private val any = SaverScope { true }
    private fun again(m: ComposeMode?): ComposeMode? = ComposeMode.Saver.restore(with(ComposeMode.Saver) { any.save(m) }!!)

    @Test
    fun `a reply stays a reply and an edit an edit`() {
        for (m in listOf(null, ComposeMode.Reply("m_1", "Paati", "First dosa"), ComposeMode.Edit("m_2", "Yes"))) assertEquals(m, again(m))
    }

    @Test
    fun `an edit that wasn't saved doesn't become a new message`() {
        assertEquals("", draftOf("Yes, almost", ComposeMode.Edit("m_2", "Yes")))
        assertEquals("On my way", draftOf("On my way", null))
        assertEquals("On my way", draftOf("On my way", ComposeMode.Reply("m_1", "Paati", "First dosa")))
    }
}
