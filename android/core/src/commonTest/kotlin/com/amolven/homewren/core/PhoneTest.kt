package com.amolven.homewren.core

import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.CallLine
import com.amolven.homewren.core.api.CallRemote
import com.amolven.homewren.core.api.CallTransfer
import com.amolven.homewren.core.api.CallTransferredFrom
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.From
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Line
import com.amolven.homewren.core.api.LinePerson
import com.amolven.homewren.core.api.LineUse
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.core.api.Voicemail
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.text.Texts
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Calls through a bridge (§10.11): the web client's test/phone.test.ts, plus what only this app decides. */
class PhoneTest {
    private val call = Call(
        id = "k_1", conv = "c_1", by = "tel/+14155550123", state = "active", line = CallLine("b_1/us", "+1 415 555 0100"),
        remote = CallRemote("tel/+14155550123", "answered"),
    )
    private fun name(a: String) = a.replaceFirstChar { it.uppercase() }
    private val line = Line("b_1/us", "tel", "+1 415 555 0100", "alice", own = true, available = true, people = listOf(LinePerson("bob")))
    private fun far(state: String, reason: String? = null) = call.copy(remote = CallRemote("", state, reason))
    private fun passing(state: String, mode: String = "ask") = call.copy(transfer = CallTransfer("bob", "k_2", mode, state))
    private fun from(mode: String, state: String, returned: Boolean = false) = call.copy(transferredFrom = CallTransferredFrom("alice", "k_1", mode, state, returned))

    @Test
    fun `numbers as people type them`() {
        for (q in listOf("4155550123", "(415) 555-0123", "1 415 555 0123", "+1 415.555.0123", "+14155550123")) assertEquals("+14155550123", Phone.parse(q), q)
        assertEquals("+16045550142", Phone.parse("604-555-0142"))
        assertEquals("+442079460123", Phone.parse("+44 20 7946 0123"))
        assertEquals("+442079460123", Phone.parse("011 44 20 7946 0123"))
        for (q in listOf("", "+", "bob", "555-0123", "415555012", "115 555 0123", "matrix/415", "bob4155550123", "+1 415 055 0123")) assertNull(Phone.parse(q), q)
        assertEquals("+1 415 555 0123", Phone.pretty("+14155550123"))
        assertEquals("+442079460123", Phone.pretty("+442079460123"))
        assertEquals("+14155550123", Phone.numberOf("tel/+14155550123"))
        assertNull(Phone.numberOf("alice"))
    }

    @Test
    fun `emergency numbers are never phone numbers to call`() {
        for (q in listOf("911", "9-1-1", "1911", "+1 911", "112", "999", "933")) {
            assertTrue(Phone.isEmergency(q), q)
            assertNull(Phone.parse(q), q)
        }
        assertFalse(Phone.isEmergency("4155550911"))
    }

    @Test
    fun `the far side in words`() {
        assertEquals("Ringing…", Phone.remoteText(far("ringing")))
        assertEquals("Busy.", Phone.failure(far("busy")))
        assertEquals("This number isn’t in service.", Phone.failure(far("failed", "This number isn’t in service.")))
        assertNull(Phone.failure(call))
    }

    @Test
    fun `who a call can go to`() {
        val mine = listOf(line)
        val bobs = listOf(line.copy(own = false, people = emptyList()))
        assertEquals(listOf("bob"), Phone.transferTargets(call, mine))
        assertEquals(emptyList(), Phone.transferTargets(call.copy(state = "ringing"), mine))
        assertEquals(emptyList(), Phone.transferTargets(passing("talking"), mine))
        assertEquals(listOf("bob"), Phone.transferTargets(passing("declined"), mine))
        assertEquals(emptyList(), Phone.transferTargets(call, bobs))
        assertEquals(listOf("alice"), Phone.transferTargets(from("now", "done"), bobs))
        assertEquals(emptyList(), Phone.transferTargets(from("ask", "asking"), bobs))
        assertEquals(listOf("bob"), Phone.transferTargets(from("now", "done", returned = true), mine))
        assertEquals(emptyList(), Phone.transferTargets(call.copy(line = null, remote = null), mine))
    }

    @Test
    fun `transfers, lines and usage in words`() {
        assertEquals("Transferred by Alice", Phone.transferredText(from("now", "done"), ::name))
        assertEquals("Alice wants to pass this call to you", Phone.transferredText(from("ask", "asking"), ::name))
        assertEquals("Back to you: nobody took the call", Phone.transferredText(from("now", "done", returned = true), ::name))
        assertEquals("Ringing Bob. The caller is on hold.", Phone.transferText(passing("ringing"), ::name))
        assertEquals("Your number", Phone.lineNote(line, ::name))
        assertEquals("Alice’s number, calls only · 12 min left today", Phone.lineNote(line.copy(own = false, minutesLeft = 12), ::name))
        assertEquals("The bridge isn’t running.", Phone.lineNote(line.copy(available = false, why = "The bridge isn’t running."), ::name))
        val rows = Phone.sumUsage(
            listOf(
                LineUse("2026-12-20", "us", "alice", 1, 60, 0.01, "USD"), LineUse("2026-12-20", "us", "bob", 2, 100, 0.02, "USD"),
                LineUse("2026-12-21", "us", "bob", 1, 50, 0.01, "USD"),
            ),
        )
        assertEquals(listOf(Triple("bob", 3, 150), Triple("alice", 1, 60)), rows.map { Triple(it.addr, it.calls, it.seconds) })
        assertEquals("about $0.42 USD", Phone.costText(0.421, "USD"))
        assertEquals("about $0.01 USD", Phone.costText(0.001, "USD"))
        assertEquals("about $12.05 USD", Phone.costText(12.05, "USD"))
        assertEquals("", Phone.costText(0.0, "USD"))
        assertEquals("3 min", Phone.minutes(121))
    }

    @Test
    fun `a caller leaving a message doesn't ring, and passed or failed calls say so in the log`() {
        val ringing = call.copy(state = "ringing", remote = CallRemote("tel/+14155550123", "calling"))
        assertTrue(Calls.shouldRing(ringing, { it == "alice" }, 0))
        assertFalse(Calls.shouldRing(ringing.copy(remote = CallRemote("", "voicemail")), { it == "alice" }, 0))
        assertFalse(Calls.keepsRinging(ringing.copy(remote = CallRemote("", "voicemail"))) { it == "alice" })
        fun row(c: Call) = Message("m_1", from = From(c.by), type = Message.TYPE_CALL, call = c)
        val ended = call.copy(state = "ended", startedAt = "2026-12-14T19:00:00Z", answeredAt = "2026-12-14T19:00:10Z", endedAt = "2026-12-14T19:00:40Z")
        assertEquals("Voice call · 30 s · Passed to Bob", Calls.line(row(ended.copy(transfer = CallTransfer("bob", "k_2", "now", "sent"))), { it == "alice" }, ::name).text)
        assertEquals("Voice call · Busy", Calls.line(row(ended.copy(by = "alice", endReason = "missed", remote = CallRemote("", "busy"))), { it == "alice" }, ::name).text)
        assertEquals("Voicemail · 0:07", Texts.preview(Message("m_2", from = From("tel/+14155550123"), type = Message.TYPE_FILE, voicemail = Voicemail("k_1", 7))))
    }

    @Test
    fun `a bridge's delivery report marks my message, and line changes are fetched`() {
        val r = Recorded.load()
        val (store, rec) = recordedStore(r)
        val conv = r.direct
        val e = store.entry(conv)!!
        store.upsertMessage(Message("m_status", conv = conv, n = 9_000, from = From(r.me.addr)))
        fun status(seq: Long, json: String) = store.applyEvents(listOf(Event(seq, "msg.status", conv, data = Hfcp.json.parseToJsonElement(json))))
        status(store.lastSeq + 1, """{"message":"m_status","status":"failed","reason":"It’s a landline."}""")
        assertEquals("It’s a landline.", e.message("m_status")?.undelivered)
        status(store.lastSeq + 1, """{"message":"m_status","status":"sent"}""")
        assertNull(e.message("m_status")?.undelivered)
        rec.log.clear()
        store.applyEvents(listOf(Event(store.lastSeq + 1, "lines.updated")))
        assertEquals(listOf("lines"), rec.log)
        store.setLines(listOf(line))
        assertEquals("+1 415 555 0123", store.personName("tel/+14155550123"))
    }

    @Test
    fun `the server's shapes`() {
        val c = Hfcp.json.decodeFromString(
            Call.serializer(),
            """{"id":"k_2","conv":"c_2","kind":"audio","by":"tel/+14155550123","state":"ringing","line":{"id":"b_1/us","label":"Home"},
               "remote":{"addr":"tel/+14155550123","state":"calling"},"transferred_from":{"by":"alice","call":"k_1","mode":"ask","state":"asking"}}""",
        )
        assertTrue(c.bridged)
        assertEquals("alice", c.transferredFrom?.by)
        val l = Hfcp.json.decodeFromString(Line.serializer(), """{"id":"b_1/us","net":"tel","label":"Home","owner":"alice","own":false,"available":true,"minutes_per_day":60,"minutes_left":12}""")
        assertEquals(12, l.minutesLeft)
    }
}
