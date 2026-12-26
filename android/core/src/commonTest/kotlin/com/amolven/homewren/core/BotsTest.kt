// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core

import com.amolven.homewren.core.api.BotCommand
import com.amolven.homewren.core.api.Bots
import com.amolven.homewren.core.api.CommandOption
import com.amolven.homewren.core.api.Interaction
import com.amolven.homewren.core.api.Member
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.text.Texts
import kotlinx.serialization.json.JsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class BotsTest {
    @Test
    fun whatIsBeingTyped() {
        assertEquals(Bots.Typing.Command("we"), Bots.typing("/We"))
        assertEquals(Bots.Typing.Command(""), Bots.typing("/"))
        assertNull(Bots.typing("/weather Pune"))
        assertNull(Bots.typing("and/or"))
        assertEquals(Bots.Typing.Mention("bo", 3), Bots.typing("hi @Bo"))
        assertEquals(Bots.Typing.Mention("b", 3), Bots.typing("hi @Bob, there", cursor = 5))
        assertNull(Bots.typing("bob@example"))
    }

    @Test
    fun peopleByAnyWordOfTheirName() {
        val all = listOf(Member("bob", "Bob Smith"), Member("dave", "Dave"))
        assertEquals(listOf("bob"), Bots.people(all, "sm").map { it.addr })
        assertEquals(listOf("dave"), Bots.people(all, "da").map { it.addr })
        assertEquals(2, Bots.people(all, "").size)
    }

    @Test
    fun mentionsAreWholeNamesInCodePoints() {
        val people = listOf("Bob" to "bob", "Bob Smith" to "smith", "Dave" to "dave", "Dave" to "dave@d.example")
        fun spans(text: String) = Texts.makeBody(text, people).spans.map { "${it.t} ${it.s}-${it.e} ${it.addr ?: it.href}" }
        assertEquals(listOf("mention 0-10 smith", "mention 15-19 bob"), spans("@Bob Smith and @Bob"))
        assertEquals(listOf("mention 2-6 bob"), spans("\uD83D\uDE00 @Bob"))
        assertEquals(emptyList(), spans("@Bobby and x@Bob"))
        assertEquals(emptyList(), spans("@Dave")) // Two people have that name.
        assertEquals(listOf("link 0-22 https://x.example/@Bob"), spans("https://x.example/@Bob"))
    }

    @Test
    fun aFilledInForm() {
        val c = BotCommand("weather", "weather", options = listOf(CommandOption("city", required = true), CommandOption("days", type = "integer"), CommandOption("wind", type = "boolean")))
        assertEquals("Fill in “city”.", Bots.fill(c, emptyMap()).error)
        assertEquals("“days” must be a whole number.", Bots.fill(c, mapOf("city" to "Pune", "days" to "1.5")).error)
        assertEquals(mapOf("city" to JsonPrimitive("Pune"), "days" to JsonPrimitive(3L)), Bots.fill(c, mapOf("city" to " Pune ", "days" to "3")).options.toMap())
    }

    @Test
    fun aPressWaitsForTheBot() {
        val store = ChatStore()
        fun states() = store.interactions.map { it.state }
        store.addInteraction(Interaction("k1", "c1", "chores", message = "m1", action = "a"))
        store.addInteraction(Interaction("k2", "c1", "chores", message = "m1", action = "b"))
        assertEquals(listOf("k2"), store.interactions.map { it.key })
        store.interactionStarted("k2", "i2")
        store.interactionSilent("k2")
        assertEquals(listOf(Interaction.State.Silent), states())
        store.dropInteraction("k2")
        assertEquals(emptyList(), states())
    }
}
