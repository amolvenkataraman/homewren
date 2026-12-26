// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core

import com.amolven.homewren.core.api.AccountLimits
import com.amolven.homewren.core.api.Body
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.ItemChange
import com.amolven.homewren.core.api.Later
import com.amolven.homewren.core.api.ListItem
import com.amolven.homewren.core.api.Lists
import com.amolven.homewren.core.api.Member
import com.amolven.homewren.core.api.Poll
import com.amolven.homewren.core.api.PollOption
import com.amolven.homewren.core.api.Polls
import com.amolven.homewren.core.api.SendTimes
import kotlinx.datetime.Instant
import kotlinx.datetime.LocalTime
import kotlinx.datetime.TimeZone
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Polls and shared lists (spec §6.5), send later (§7.1) and account limits (§6.15): the pure rules. */
class CardsTest {
    private val me = { a: String -> a == "alice" }
    private fun poll(vararg votes: List<String>, multiple: Boolean = false, closed: Boolean = false) =
        Poll("Dinner?", votes.mapIndexed { i, v -> PollOption("o$i", v) }, multiple, closed)

    @Test
    fun `a poll's rows show shares of people and my choice`() {
        val p = poll(listOf("alice", "bob"), listOf("bob"), emptyList(), multiple = true)
        assertEquals(2, Polls.voters(p))
        assertEquals(listOf(100, 50, 0), Polls.rows(p, me).map { it.share })
        assertEquals(listOf(true, false, false), Polls.rows(p, me).map { it.mine })
        assertTrue(Polls.rows(p, me).none { it.won })
        assertEquals(listOf(true, true, false), Polls.rows(poll(listOf("alice"), listOf("bob"), emptyList(), closed = true), me).map { it.won })
        assertTrue(Polls.rows(poll(emptyList(), emptyList(), closed = true), me).none { it.won })
        assertEquals(listOf("No votes yet", "1 person voted", "2 people voted"), listOf(poll(emptyList()), poll(listOf("bob")), p).map(Polls::turnout))
    }

    @Test
    fun `a tap sends the whole choice`() {
        val one = poll(listOf("alice"), emptyList())
        assertEquals(listOf(1), Polls.choose(one, me, 1))
        assertEquals(emptyList(), Polls.choose(one, me, 0))
        assertEquals(listOf(0, 1), Polls.choose(one.copy(multiple = true), me, 1))
    }

    @Test
    fun `typed choices`() {
        assertEquals("Give at least two choices.", Polls.read(listOf("Pizza", " ", "")).error)
        assertEquals("“Pizza” is there twice.", Polls.read(listOf("Pizza", "pizza ")).error)
        assertEquals(Polls.Typed(listOf("Pizza", "Pasta"), null), Polls.read(listOf(" Pizza", "Pasta", "")))
    }

    @Test
    fun `a list shows my changes at once, ticked ones last`() {
        val items = listOf(ListItem("1", "Milk"), ListItem("2", "Eggs", done = true), ListItem("3", "Bread"))
        assertEquals(listOf("1", "3", "2"), Lists.shown(items, emptyMap()).map { it.id })
        val mine = mapOf("1" to ItemChange(done = true), "3" to ItemChange(gone = true), "4" to ItemChange(text = "Tea"), "5" to ItemChange(done = true))
        assertEquals(listOf("4" to false, "1" to true, "2" to true), Lists.shown(items, mine).map { it.id to it.done })
        // Once the server has the new one, it is there once.
        assertEquals(1, Lists.shown(items + ListItem("4", "Tea"), mine).count { it.id == "4" })
    }

    @Test
    fun `pasted text becomes items`() {
        assertEquals(listOf("Milk", "Eggs", "Bread", "-5 °C bag"), Lists.toItems("- Milk\n\n* Eggs\r\n[x] Bread\n-5 °C bag"))
        assertEquals(200, Lists.toItems("a".repeat(300)).single().length)
        assertEquals("👍".repeat(200), Lists.toItems("👍".repeat(201)).single())
    }

    private val utc = TimeZone.UTC
    private fun quick(now: String) = SendTimes.quick(Instant.parse(now), utc).map { it.label to it.at.toString() }

    @Test
    fun `the times send later offers`() {
        // A Friday.
        assertEquals(
            listOf("In an hour" to "2026-12-25T11:05:00Z", "This evening" to "2026-12-25T18:00:00Z", "Tomorrow morning" to "2026-12-26T08:00:00Z", "Monday morning" to "2026-12-28T08:00:00Z"),
            quick("2026-12-25T10:01:00Z"),
        )
        // Sunday evening: this evening is over, and tomorrow is Monday.
        assertEquals(listOf("In an hour", "Tomorrow morning"), quick("2026-12-27T17:00:00Z").map { it.first })
        assertEquals("2027-01-04T08:00:00Z", quick("2026-12-28T10:00:00Z").last().second)
    }

    @Test
    fun `typed times`() {
        for ((t, want) in listOf("18:30" to LocalTime(18, 30), "8" to LocalTime(8, 0), "1830" to LocalTime(18, 30), "830" to LocalTime(8, 30), "6:30 pm" to LocalTime(18, 30),
            "12 AM" to LocalTime(0, 0), "12pm" to LocalTime(12, 0), "8.15" to LocalTime(8, 15), "9:05 p.m." to LocalTime(21, 5))) assertEquals(want, SendTimes.parseClock(t), t)
        for (t in listOf("", "25:00", "18:60", "13 pm", "0am", "noon", "18:3", "-1")) assertNull(SendTimes.parseClock(t), t)
    }

    @Test
    fun `chosen times that can't be`() {
        val now = Instant.parse("2026-12-25T10:00:00Z")
        assertEquals("Choose a day and a time.", SendTimes.error(null, now))
        assertEquals("That time has passed.", SendTimes.error(now, now))
        assertEquals("That is more than a year away.", SendTimes.error(Instant.parse("2027-12-26T10:00:00Z"), now))
        assertNull(SendTimes.error(Instant.parse("2026-12-25T10:01:00Z"), now))
    }

    @Test
    fun `what waits in a chat, in words`() {
        val now = Instant.parse("2026-12-25T10:00:00Z")
        fun l(at: String, state: String = "waiting", error: String? = null) = Later("l$at", "c", at, state, error, body = Body("Happy birthday"))
        val today = l("2026-12-25T18:00:00Z")
        val tomorrow = l("2026-12-26T08:00:00Z")
        fun say(vararg list: Later) = SendTimes.summary(list.toList(), now, utc, use24 = true)
        assertEquals("", say())
        assertEquals("Sends today 18:00 · Happy birthday", say(today))
        assertEquals("2 messages to send later, next tomorrow 08:00", say(tomorrow, l("2027-01-09T08:00:00Z")))
        assertEquals("A message to send later wasn’t sent", say(today, l("2026-12-24T08:00:00Z", "failed", "You left this chat.")))
        assertTrue(SendTimes.read("2027-01-09T08:00:00Z", now, utc, use24 = true).let { "9" in it && it.endsWith(", 08:00") })
        assertEquals("Not sent: You left.", SendTimes.state(l("2026-12-24T08:00:00Z", "failed", "You left."), now, utc, true))
        assertEquals("Waiting. No answer.", SendTimes.state(l("2026-12-24T08:00:00Z", error = "No answer."), now, utc, true))
        assertEquals("beach.jpg", Later("l", files = listOf(FileRef(id = "f", name = "beach.jpg"))).text)
    }

    @Test
    fun `account limits in words, and what they stop`() {
        assertEquals(listOf("no bots or bridges", "5 new people outside a day", "60 messages an hour outside"), AccountLimits.friend.words())
        assertEquals(listOf("calls on this server only", "no attachments", "can’t write first outside", "no messages outside"), AccountLimits("home", "off", null, 0, 0).words())
        assertEquals(emptyList(), AccountLimits().words())
        assertEquals("""{"links":"off","new_per_day":5,"per_hour":60}""", AccountLimits.friend.json().toString())
        assertEquals("{}", AccountLimits().json().toString())
        val home = listOf(Member("bob"))
        val away = home + Member("dave@d.example", network = "hfcp")
        assertEquals(listOf(false, false, false, true, true, true), listOf(null, AccountLimits.HOME, AccountLimits.OFF).let { r -> listOf(
            AccountLimits.stops(r[0], home), AccountLimits.stops(r[0], away), AccountLimits.stops(r[1], home), AccountLimits.stops(r[1], away), AccountLimits.stops(r[2], home), AccountLimits.stops(r[2], away)) })
        assertEquals(AccountLimits.Count(true, null), AccountLimits.readCount(" "))
        assertEquals(AccountLimits.Count(true, 0), AccountLimits.readCount("0"))
        for (t in listOf("-1", "1.5", "100001", "many", "99999999999999")) assertEquals(false, AccountLimits.readCount(t).ok, t)
    }

    @Test
    fun aTapChangesMyVote() {
        val one = Poll("Dinner?", listOf(PollOption("Pizza", listOf("alice")), PollOption("Curry", listOf("bob"))))
        val me = { a: String -> a == "alice" }
        assertEquals(listOf(emptyList(), listOf("bob", "alice")), Polls.chosen(one, me, "alice", listOf(1)).options.map { it.votes })
        assertEquals(listOf(emptyList(), listOf("bob")), Polls.chosen(one, me, "alice", emptyList()).options.map { it.votes })
    }

    @Test
    fun aLaterChangeKeepsWhatTheEarlierOneSaid() {
        assertEquals(ItemChange(text = "Milk", done = true), ItemChange(done = true).after(ItemChange(text = "Milk")))
        assertEquals(ItemChange(text = "Oat milk"), ItemChange(text = "Oat milk").after(ItemChange(text = "Milk")))
        assertEquals(ItemChange(text = "Milk"), ItemChange(text = "Milk").after(null))
    }
}
