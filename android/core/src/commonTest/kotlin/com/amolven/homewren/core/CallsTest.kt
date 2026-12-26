package com.amolven.homewren.core

import com.amolven.homewren.core.calls.Voicemails
import com.amolven.homewren.core.api.Voicemail
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.CallJoin
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.From
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Ts
import com.amolven.homewren.core.cache.Cache
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.calls.Recordings
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.NotificationTracker
import kotlinx.datetime.Instant
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Calls (§6.9): when a device rings and stops, how call rows read for each viewer, and who a participant is. */
class CallsTest {
    private val now = Instant.parse("2026-12-14T19:00:30Z").toEpochMilliseconds()
    private fun isMe(a: String) = a == "asha"

    private fun call(
        id: String = "k_1", by: String = "bob", state: String = "ringing", kind: String = "audio",
        participants: List<String> = listOf(by), declined: List<String> = emptyList(), conv: String = "c_1",
        started: String = "2026-12-14T19:00:00Z", answered: String? = null, ended: String? = null, reason: String? = null,
    ) = Call(id = id, conv = conv, kind = kind, by = by, state = state, startedAt = started, answeredAt = answered, endedAt = ended,
        participants = participants, declined = declined, endReason = reason)

    // ---------------------------------------------------------------- ringing

    @Test
    fun a_call_rings_though_the_clocks_disagree() {
        val phone = 1_800_000_000_000L
        val store = com.amolven.homewren.core.state.ChatStore { phone }
        assertEquals(phone, store.serverNow())
        // The server lost its clock in a power cut: its call started "in 2020", three seconds ago.
        store.applyEvents(emptyList(), null, "2020-01-01T00:00:03Z")
        val c = com.amolven.homewren.core.api.Call(id = "k_1", conv = "c_1", by = "alice", state = "ringing", startedAt = "2020-01-01T00:00:00Z")
        assertTrue(Calls.shouldRing(c, { false }, store.serverNow()))
        assertFalse(Calls.shouldRing(c, { false }, phone))
        assertEquals(42_000, Calls.ringDeadline(c, store.serverNow()) - store.serverNow())
        store.applyEvents(emptyList(), null) // an older server doesn't say
        assertEquals(phone, store.serverNow())
    }

    @Test
    fun `rings for someone else's ringing call, young enough`() {
        assertTrue(Calls.shouldRing(call(), ::isMe, now))
        // Not our own call (started on any of our devices).
        assertFalse(Calls.shouldRing(call(by = "asha"), ::isMe, now))
        // Not once it's active, or ended.
        assertFalse(Calls.shouldRing(call(state = "active", participants = listOf("bob", "carol")), ::isMe, now))
        assertFalse(Calls.shouldRing(call(state = "ended"), ::isMe, now))
        // Not older than 45 s (a /sync or cache find after a restart).
        assertFalse(Calls.shouldRing(call(started = "2026-12-14T18:59:40Z"), ::isMe, now))
        assertTrue(Calls.shouldRing(call(started = "2026-12-14T18:59:46Z"), ::isMe, now))
    }

    @Test
    fun `stops ringing when another of my devices answers or declines`() {
        // Another device of mine joined: I'm in participants.
        assertFalse(Calls.shouldRing(call(state = "active", participants = listOf("bob", "asha")), ::isMe, now))
        // Even while still "ringing" (the join hint lands before the state changes).
        assertFalse(Calls.shouldRing(call(participants = listOf("bob", "asha")), ::isMe, now))
        // Declined on another device.
        assertFalse(Calls.shouldRing(call(declined = listOf("asha")), ::isMe, now))
        // In a group, someone else declining doesn't stop me ringing.
        assertTrue(Calls.shouldRing(call(declined = listOf("carol")), ::isMe, now))
        // Once ringing, a group call someone else answered keeps ringing here; mine answered elsewhere stops it.
        val groupActive = call(state = "active", participants = listOf("bob", "carol"), declined = listOf("dave"))
        assertTrue(Calls.keepsRinging(groupActive, ::isMe))
        assertFalse(Calls.keepsRinging(groupActive.copy(participants = listOf("bob", "asha")), ::isMe))
        assertFalse(Calls.keepsRinging(groupActive.copy(declined = listOf("asha")), ::isMe))
        assertFalse(Calls.keepsRinging(groupActive.copy(state = "ended"), ::isMe))
    }

    @Test
    fun `ring target skips calls dismissed here and picks the oldest`() {
        val a = call(id = "k_a", conv = "c_a", started = "2026-12-14T19:00:10Z")
        val b = call(id = "k_b", conv = "c_b", started = "2026-12-14T19:00:05Z")
        assertEquals("k_b", Calls.ringTarget(listOf(a, b), ::isMe, now, emptySet())?.id)
        assertEquals("k_a", Calls.ringTarget(listOf(a, b), ::isMe, now, setOf("k_b"))?.id)
        assertNull(Calls.ringTarget(listOf(a, b), ::isMe, now, setOf("k_a", "k_b")))
        // The deadline is 45 s after the call started (or after we first saw it, if that was earlier).
        assertEquals(Instant.parse("2026-12-14T19:00:45Z").toEpochMilliseconds(), Calls.ringDeadline(call(), now))
    }

    @Test
    fun `end for everyone is for the caller or a group owner`() {
        assertTrue(Calls.canEndForEveryone(call(by = "asha"), ::isMe, group = false, owner = false))
        assertFalse(Calls.canEndForEveryone(call(), ::isMe, group = false, owner = true))
        assertTrue(Calls.canEndForEveryone(call(), ::isMe, group = true, owner = true))
        assertFalse(Calls.canEndForEveryone(call(), ::isMe, group = true, owner = false))
    }

    // ---------------------------------------------------------------- call rows

    private fun row(c: Call?, fallback: String? = null) =
        Message(id = "m", conv = "c_1", n = 5, from = From(c?.by ?: "bob"), ts = Ts(recv = "2026-12-14T19:01:00Z"), type = Message.TYPE_CALL,
            fallback = fallback, call = c)

    @Test
    fun `call rows are worded for the viewer`() {
        val noAnswer = row(call(by = "asha", state = "ended", ended = "2026-12-14T19:00:45Z", reason = "missed"))
        assertEquals(Calls.Line("Voice call · No answer", false), Calls.line(noAnswer, ::isMe))
        assertEquals(Calls.Line("Missed voice call", true), Calls.line(noAnswer) { it == "bob" })

        val cancelled = row(call(by = "asha", state = "ended", ended = "2026-12-14T19:00:08Z", reason = "missed", kind = "video"))
        assertEquals("Video call · Cancelled", Calls.line(cancelled, ::isMe).text)

        val declined = row(call(by = "asha", state = "ended", declined = listOf("bob"), ended = "2026-12-14T19:00:09Z", reason = "declined"))
        assertEquals(Calls.Line("Voice call · Declined", false), Calls.line(declined, ::isMe))
        assertEquals(Calls.Line("You declined a voice call", false), Calls.line(declined) { it == "bob" })
        assertEquals(Calls.Line("Missed voice call", true), Calls.line(declined) { it == "carol" })

        // A group call I declined that others answered isn't "missed" for me... and one I declined that ended unanswered.
        val iDeclinedMissed = row(call(by = "bob", state = "ended", declined = listOf("asha"), ended = "2026-12-14T19:00:45Z", reason = "missed"))
        assertEquals("You declined a voice call", Calls.line(iDeclinedMissed, ::isMe).text)

        val answered = row(call(by = "bob", state = "ended", kind = "video", answered = "2026-12-14T19:00:03Z", ended = "2026-12-14T19:00:08Z", reason = "hangup"))
        assertEquals(Calls.Line("Video call · 5 s", false), Calls.line(answered, ::isMe))
        val long = row(call(by = "bob", state = "ended", answered = "2026-12-14T19:00:00Z", ended = "2026-12-14T20:05:00Z", reason = "hangup"))
        assertEquals("Voice call · 1 h 5 min", Calls.line(long, ::isMe).text)

        assertEquals("Video call failed", Calls.line(row(call(kind = "video", state = "ended", reason = "failed")), ::isMe).text)
        // No call object (an old server): the server's fallback.
        assertEquals(Calls.Line("Missed voice call", true), Calls.line(row(null, fallback = "Missed voice call"), ::isMe))
    }

    @Test
    fun `durations and the call clock`() {
        assertEquals("0 s", Calls.duration(-5))
        assertEquals("59 s", Calls.duration(59_000))
        assertEquals("3 min", Calls.duration(170_000))
        assertEquals("0:07", Calls.clock(7_400))
        assertEquals("12:34", Calls.clock((12 * 60 + 34) * 1000L))
        assertEquals("1:02:03", Calls.clock((3600 + 2 * 60 + 3) * 1000L))
    }

    @Test
    fun `list previews and missed-call notifications use the viewer's wording`() {
        val r = Recorded.load()
        val (store, _) = recordedStore(r)
        val mine = row(call(by = r.asha, state = "ended", ended = "2026-12-14T19:00:45Z", reason = "missed", conv = r.direct)).copy(conv = r.direct, from = From(r.asha))
        assertEquals("Voice call · No answer", store.preview(mine))
        val theirs = row(call(by = r.bob, state = "ended", ended = "2026-12-14T19:00:45Z", reason = "missed", conv = r.direct)).copy(conv = r.direct, from = From(r.bob))
        assertEquals("Missed voice call", store.preview(theirs))

        val tracker = NotificationTracker(store)
        val e = store.entry(r.direct)!!
        // An answered call doesn't notify; a missed one does, with the viewer's wording.
        val answered = theirs.copy(id = "m_ans", n = 900, call = call(by = r.bob, state = "ended", answered = "2026-12-14T19:00:03Z",
            ended = "2026-12-14T19:00:08Z", reason = "hangup", conv = r.direct))
        tracker.message(e, answered, "msg.new")
        assertTrue(tracker.drain().isEmpty())
        tracker.message(e, theirs.copy(id = "m_miss", n = 901), "msg.new")
        val thread = tracker.drain().single().second!!
        assertEquals("Missed voice call", thread.lines.last().text)
    }

    // ---------------------------------------------------------------- recording

    @Test
    fun `a call that was recorded says so for good`() {
        val c = call(state = "ended", ended = "2026-12-14T19:03:00Z", reason = "hangup")
        val plain = Calls.line(row(c), ::isMe).text
        assertEquals("$plain · Recorded", Calls.line(row(c.copy(recorded = true)), ::isMe).text)
    }

    @Test
    fun `the tone counts once both notes have sounded`() = kotlinx.coroutines.runBlocking {
        val at = ArrayList<Long>()
        val t0 = System.nanoTime()
        val now = { (System.nanoTime() - t0) / 1_000_000 }
        assertTrue(Recordings.soundTone { at.add(now()) })
        assertEquals(2, at.size)
        assertTrue(at[1] - at[0] >= Recordings.NOTE_MS, "the second note cuts off the first: $at")
        assertTrue(now() - at[1] >= Recordings.NOTE_MS + Recordings.OUTPUT_MS, "confirmed before the end: $at, ${now()}")
        var n = 0
        assertFalse(Recordings.soundTone { ++n < 2 }) // the second didn't play
        assertFalse(Recordings.soundTone { false })
    }

    @Test
    fun `who may record, and what everyone reads about it`() {
        val c = call(by = "bob", state = "active")
        assertTrue(Recordings.mayRecord("anyone", c, ::isMe))
        assertFalse(Recordings.mayRecord("starter", c, ::isMe))
        assertTrue(Recordings.mayRecord("starter", c.copy(by = "asha"), ::isMe))
        // On a phone line the person who answered here counts as the starter.
        assertTrue(Recordings.mayRecord("starter", c.copy(by = "phone_1", remote = com.amolven.homewren.core.api.CallRemote("phone_1", "answered")), ::isMe))
        assertFalse(Recordings.mayRecord("off", c, ::isMe))
        assertFalse(Recordings.mayRecord(null, c, ::isMe)) // an older server
        assertFalse(Recordings.mayRecord("anyone", c.copy(state = "ringing"), ::isMe))
        val name = { a: String -> a.replaceFirstChar { it.uppercase() } }
        assertNull(Recordings.before(c, ::isMe, name))
        assertEquals("Being recorded by Bob", Recordings.before(c.copy(recording = com.amolven.homewren.core.api.CallRecording("bob")), ::isMe, name))
        assertEquals("started by you", Recordings.startedBy("asha", ::isMe, name))
        assertEquals("Bob stopped the recording", Recordings.ended("stopped", "bob", ::isMe, name))
        assertNull(Recordings.ended("ended", null, ::isMe, name))
        for (r in listOf("unsupported", "unconfirmed", "max_length", "quota", "disk", "codec", "transfer", "failed", "new")) assertTrue(Recordings.ended(r, "bob", ::isMe, name)!!.contains("ecording"))
    }

    // ---------------------------------------------------------------- voicemail

    @Test
    fun `a voicemail joins its missed call's notification without a second alert`() {
        val r = Recorded.load()
        val (store, _) = recordedStore(r)
        val e = store.entry(r.direct)!!
        val tracker = NotificationTracker(store)
        val missed = row(call(by = r.bob, state = "ended", ended = "2026-12-14T19:00:45Z", reason = "missed", conv = r.direct)).copy(id = "m_miss", n = 901, conv = r.direct, from = From(r.bob))
        val left = Message("m_vm", r.direct, 902, From(r.bob), type = Message.TYPE_FILE, voicemail = Voicemail(missed.call!!.id, 14))
        tracker.message(e, missed, "msg.new")
        assertFalse(tracker.drain().single().second!!.update)
        tracker.message(e, left, "msg.new")
        val joined = tracker.drain().single().second!!
        assertTrue(joined.update)
        assertEquals(listOf("Missed voice call · Voicemail · 0:14"), joined.lines.map { it.text })
        // Read or cleared meanwhile: the voicemail is news of its own.
        tracker.clear(r.direct)
        tracker.drain()
        tracker.message(e, left, "msg.new")
        assertFalse(tracker.drain().single().second!!.update)
    }

    @Test
    fun `only my newest unanswered call offers to leave a message`() {
        val r = Recorded.load()
        val (store, _) = recordedStore(r)
        val e = store.entry(r.direct)!!
        val c = call(by = r.asha, state = "ended", ended = "2026-12-14T19:00:45Z", reason = "missed", conv = r.direct).copy(takesVoicemail = true)
        val mine = row(c).copy(id = "m_c", n = 901, conv = r.direct, from = From(r.asha))
        assertTrue(Voicemails.offers(e, mine, store::isMe))
        assertFalse(Voicemails.offers(e, mine.copy(call = c.copy(takesVoicemail = false)), store::isMe))
        assertFalse(Voicemails.offers(e, mine.copy(call = c.copy(by = r.bob)), store::isMe))
        store.upsertMessage(Message("m_vm", r.direct, 902, From(r.asha), type = Message.TYPE_FILE, voicemail = Voicemail(c.id, 14)))
        assertFalse(Voicemails.offers(store.entry(r.direct)!!, mine, store::isMe))
    }

    @Test
    fun `a WAV header and levels`() {
        val h = Voicemails.wavHeader(32_000)
        assertEquals("RIFF", h.decodeToString(0, 4))
        assertEquals("WAVEfmt ", h.decodeToString(8, 16))
        fun int(at: Int) = (0..3).sumOf { (h[at + it].toInt() and 0xff) shl (8 * it) }
        assertEquals(listOf(32_036, 16_000, 32_000, 32_000), listOf(int(4), int(24), int(28), int(40)))
        assertEquals(0f, Voicemails.level(ShortArray(10), 10))
        assertTrue(Voicemails.level(ShortArray(10) { 16_000 }, 10) > 0.8f)
    }

    // ---------------------------------------------------------------- participants

    @Test
    fun `participants map to members by addr, never by name`() {
        assertEquals("bob", Calls.participantAddr(mapOf("addr" to "bob", "user" to "u_1"), null))
        assertEquals("bob", Calls.participantAddr(emptyMap(), """{"addr":"bob","user":"u_1"}"""))
        assertNull(Calls.participantAddr(emptyMap(), "not json"))
        assertNull(Calls.participantAddr(emptyMap(), """{"addr":5}"""))
        assertNull(Calls.participantAddr(emptyMap(), null))
    }

    @Test
    fun `tile labels number second devices`() {
        val people = listOf(
            Calls.Who("d_me", "asha", local = true),
            Calls.Who("d_bob1", "bob", local = false),
            Calls.Who("d_me2", "asha", local = false),
            Calls.Who("d_bob2", "bob", local = false),
            Calls.Who("d_me3", "asha", local = false),
            Calls.Who("d_x", null, local = false),
        )
        val names = mapOf("bob" to "Bob")
        val labels = Calls.labels(people, ::isMe) { names[it] ?: it }
        assertEquals(
            listOf("You", "Bob", "You (other device)", "Bob (2)", "You (other device 2)", "Someone"),
            people.map { labels[it.identity] },
        )
        // Our own other devices aren't someone answering.
        assertEquals(3, Calls.others(people, ::isMe))
        assertEquals(0, Calls.others(listOf(people[0], people[2]), ::isMe))
    }

    // ---------------------------------------------------------------- the store's calls

    private fun event(seq: Long, type: String, c: Call) =
        Event(seq = seq, type = type, conv = c.conv, at = "2026-12-14T19:00:00Z", data = Hfcp.json.encodeToJsonElement(Call.serializer(), c))

    @Test
    fun `the store follows call events, sync and the cache`() {
        val r = Recorded.load()
        val (store, rec) = recordedStore(r)
        val c = call(by = r.bob, conv = r.direct, participants = listOf(r.bob))
        store.applyEvents(listOf(event(9_001, "call.started", c)))
        assertEquals(c, store.call(r.direct))
        assertTrue("call call.started" in rec.log)

        // Bob's call is answered on another of Asha's devices: the store has the update, and this device stops ringing.
        val answered = c.copy(state = "active", participants = listOf(r.bob, r.asha), answeredAt = "2026-12-14T19:00:10Z")
        store.applyEvents(listOf(event(9_002, "call.updated", answered)))
        assertEquals("active", store.call(r.direct)?.state)
        assertFalse(Calls.shouldRing(store.call(r.direct)!!, store::isMe, now))

        // Cached with the head and restored.
        val head = Cache.head(store)!!
        assertEquals(listOf(answered), head.calls)
        val restored = ChatStore { now }
        Cache.restore(restored, Cache.decodeHead(Cache.encodeHead(head))!!, store.conversations().mapNotNull { Cache.conv(store, it.id) })
        assertEquals(answered, restored.call(r.direct))

        store.applyEvents(listOf(event(9_003, "call.ended", answered.copy(state = "ended", endReason = "hangup"))))
        assertNull(store.call(r.direct))

        // GET …/call answering null clears it; a call for a conversation we don't have is ignored.
        store.setCall(r.direct, c)
        assertEquals(c, store.call(r.direct))
        store.setCall(r.direct, null)
        assertNull(store.call(r.direct))
        store.applyEvents(listOf(event(9_004, "call.started", c.copy(id = "k_2", conv = "c_unknown"))))
        assertNull(store.call("c_unknown"))

        // /sync lists calls in progress.
        store.bootstrap(r.snapshot.copy(calls = listOf(c)))
        assertEquals(c, store.call(r.direct))
        store.reset()
        assertTrue(store.calls().isEmpty())
    }

    @Test
    fun `start and join answers decode`() {
        val j = Hfcp.json.decodeFromString(
            CallJoin.serializer(),
            """{"call":{"id":"k_1","conv":"c_1","kind":"video","by":"bob","state":"ringing","started_at":"2026-12-14T19:00:00Z",
               "answered_at":null,"ended_at":null,"participants":["bob"],"declined":[],"end_reason":null},
               "media":{"v":2,"ice_servers":[]}}""",
        )
        assertEquals("video", j.call.kind)
        assertTrue(j.call.ringing)
        assertEquals(2, j.media.v)
        assertTrue(j.media.iceServers.isEmpty(), "no STUN or TURN (§6.9)")
    }

    @Test
    fun `discovery says calls are version 2`() {
        val d = Hfcp.json.decodeFromString(
            com.amolven.homewren.core.api.Discovery.serializer(),
            """{"hfcp":"0.1","api":"https://chat.home.example/v1","profiles":["core","calls"],"calls":{"v":2,"udp":7882,"tcp":7881}}""",
        )
        assertEquals(2, d.calls?.v)
        assertEquals(7882, d.calls?.udp)
        assertEquals(null, d.calls?.mediaUrl)
    }
}
