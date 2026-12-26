package com.amolven.homewren.core

import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.From
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Ts
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.Pending
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The state engine against the recorded event sequence (see [Recorded]). */
class SyncEngineStateTest {
    private val r = Recorded.load()

    private fun pendingFor(conv: String, txn: String, text: String) =
        Pending(txn = txn, conv = conv, type = Message.TYPE_TEXT, text = text, replyTo = null, persist = true, sent = "2026-12-14T19:10:56Z")

    @Test
    fun `bootstrap from the snapshot`() {
        val (store, _) = recordedStore(r)
        val e = store.entry(r.direct)!!
        assertEquals("Bob", store.title(e))
        assertEquals(listOf("Dinner at 7?"), e.messages.map { it.body?.text })
        assertEquals(0, e.unread) // our own message
        assertEquals(r.snapshot.seq, store.lastSeq)
        assertFalse(e.hasMore) // the loaded messages start at n=1
    }

    @Test
    fun `our send is matched by device and txn, not by text`() {
        val (store, _) = recordedStore(r)
        store.addPending(pendingFor(r.direct, "t-second", "Bring bread"))
        store.addPending(pendingFor(r.direct, "t-unrelated", "Bring bread"))
        store.applyEvents(listOf(r.event("msg.new", 0)))
        val e = store.entry(r.direct)!!
        assertEquals(listOf("t-unrelated"), e.pending.map { it.txn }) // only the echoed txn went
        assertEquals(listOf("Dinner at 7?", "Bring bread"), e.messages.map { it.body?.text })
    }

    @Test
    fun `the same txn from another device of ours is not our pending copy`() {
        val (store, _) = recordedStore(r)
        store.addPending(pendingFor(r.direct, "t-second", "Bring bread"))
        val echoed = r.message("msg.new", 0)
        store.upsertMessage(echoed.copy(from = From(echoed.from.addr, "d_someotherdevice")))
        assertEquals(1, store.entry(r.direct)!!.pending.size)
    }

    @Test
    fun `the whole recording, step by step`() {
        val (store, rec) = recordedStore(r)
        store.addPending(pendingFor(r.direct, "t-second", "Bring bread"))
        val events = r.events.events

        // Up to Bob's reaction: two messages from Bob arrived after ours.
        store.applyEvents(r.eventsUntil("reaction.added"))
        val e = store.entry(r.direct)!!
        assertTrue(e.pending.isEmpty())
        // Bob's second message is a tombstone even in its msg.new: events carry current state (§8).
        assertEquals(1, e.unread)
        assertEquals(4L, e.info.lastN)

        store.applyEvents(listOf(r.event("reaction.added")))
        val mine = e.messages.first { it.body?.text == "Bring bread" }
        assertEquals(listOf(r.bob), mine.reactions["👍"])

        store.applyEvents(listOf(r.event("msg.edited"), r.event("msg.deleted")))
        val texts = e.messages.map { if (it.deleted) "(deleted)" else it.body?.text }
        assertEquals(listOf("Dinner at 7?", "Bring bread", "Sure, see you at 7", "(deleted)"), texts)
        assertTrue(e.messages.first { it.n == 3L }.edited)
        val tombstone = e.messages.first { it.n == 4L }
        assertNull(tombstone.body)
        assertTrue(tombstone.reactions.isEmpty())
        assertEquals(1, e.unread) // the deleted one never counts

        // The group: created, Carol added (by Bob), Carol writes, renamed, history shared, Carol removed.
        store.applyEvents(events.subList(events.indexOf(r.event("conv.created")), events.indexOf(r.event("read.updated"))))
        val group = store.conversations().first { it.isGroup }
        assertEquals("Family (home)", store.title(group))
        assertEquals("shared", group.info.history)
        assertEquals(setOf(r.asha, r.bob), group.info.members.map { it.addr }.toSet())
        assertEquals(1, group.unread) // Carol's "Hi all"
        assertEquals("Hi all", store.lastMessage(group)?.body?.text)

        // Asha read the direct chat on this or another device: the count goes to 0.
        store.applyEvents(listOf(r.event("read.updated")))
        assertEquals(0, e.unread)
        assertTrue("read ${r.asha} 3" in rec.log)

        // "Book club": created, then Bob removed Asha: it disappears and the app hears so.
        store.applyEvents(events.dropWhile { it !== r.event("read.updated") }.drop(1))
        assertEquals(2, store.conversations().size)
        assertTrue("dropped Book club byMe=false" in rec.log)
        assertEquals(events.last().seq, store.lastSeq)
    }

    @Test
    fun `replaying events changes nothing`() {
        val (store, rec) = recordedStore(r)
        store.applyEvents(r.events.events, r.events.next)
        val before = store.conversations().map { it.id to it.messages }
        val logged = rec.log.size
        store.applyEvents(r.events.events, r.events.next)
        assertEquals(before, store.conversations().map { it.id to it.messages })
        assertEquals(logged, rec.log.size)
    }

    @Test
    fun `live messages reach the listener, history does not`() {
        val (store, rec) = recordedStore(r)
        store.applyEvents(r.eventsUntil("reaction.added"))
        assertEquals(3, rec.log.count { it.startsWith("message msg.new") })
        rec.log.clear()
        store.addHistory(r.direct, listOf(r.message("msg.new", 0)), more = false)
        assertTrue(rec.log.none { it.startsWith("message") })
    }

    @Test
    fun `a member added to a conversation we don't know makes the store fetch it`() {
        val (store, rec) = recordedStore(r)
        store.applyEvents(listOf(Event(seq = 9_000, type = "member.added", conv = "c_unknown", data = buildJsonObject {
            put("addr", r.asha); put("by", r.bob); put("display_name", "Asha Rao"); put("role", "member")
        })))
        assertTrue("load c_unknown" in rec.log)
    }

    @Test
    fun `a new member starts read at the conversation's last n`() {
        val (store, _) = recordedStore(r)
        store.applyEvents(r.eventsUntil("reaction.added"))
        store.applyEvents(listOf(Event(seq = 9_001, type = "member.added", conv = r.direct, data = buildJsonObject {
            put("addr", "dave"); put("by", r.bob); put("display_name", "Dave"); put("role", "member")
        })))
        val dave = store.entry(r.direct)!!.info.members.first { it.addr == "dave" }
        assertEquals(4L, dave.readN)
        assertEquals("Dave", store.personName("dave"))
    }

    @Test
    fun `session revoked for this device signs out, for another device does not`() {
        val (store, rec) = recordedStore(r)
        fun revoked(device: String?) = Event(seq = store.lastSeq + 1, type = "session.revoked", conv = null, data = buildJsonObject {
            if (device != null) put("device", device)
        })
        store.applyEvents(listOf(revoked(r.revokedDevice)))
        assertFalse("revoked" in rec.log)
        store.applyEvents(listOf(revoked(r.device)))
        assertTrue("revoked" in rec.log)
        rec.log.clear()
        store.applyEvents(listOf(revoked(null)))
        assertTrue("revoked" in rec.log)
    }

    @Test
    fun `typing comes and goes, and expires`() {
        var now = 1_000_000L
        val (store, _) = recordedStore(r) { now }
        val e = store.entry(r.direct)!!
        fun typing(on: Boolean) = Event(type = "typing", conv = r.direct, data = buildJsonObject { put("addr", r.bob); put("on", on) })
        store.applyEphemeral(typing(true))
        assertEquals(listOf("Bob"), store.typingNames(e))
        store.applyEphemeral(typing(false))
        assertEquals(emptyList(), store.typingNames(e))
        store.applyEphemeral(typing(true))
        now += ChatStore.TYPING_MS + 1
        assertTrue(store.expireTyping())
        assertEquals(emptyList(), store.typingNames(e))
        // Our own typing (from another device) is never shown.
        store.applyEphemeral(Event(type = "typing", conv = r.direct, data = buildJsonObject { put("addr", r.asha); put("on", true) }))
        assertEquals(emptyList(), store.typingNames(e))
    }

    @Test
    fun `disappearing messages stay out of the stored history and the counts`() {
        val (store, rec) = recordedStore(r)
        val m = Message(id = "m_eph", conv = r.direct, n = 0, from = From(r.bob), ts = Ts(recv = "2026-12-14T19:11:00Z"),
            body = com.amolven.homewren.core.api.Body("psst"), persist = false)
        store.applyEphemeral(Event(type = "msg.new", conv = r.direct, data = Hfcp.json.encodeToJsonElement(Message.serializer(), m)))
        val e = store.entry(r.direct)!!
        assertEquals(listOf("psst"), e.ephemeral.map { it.body?.text })
        assertEquals(1, e.messages.size)
        assertEquals(0, e.unread)
        assertTrue("message msg.new m_eph" in rec.log)
        // The same one twice is kept once.
        store.applyEphemeral(Event(type = "msg.new", conv = r.direct, data = Hfcp.json.encodeToJsonElement(Message.serializer(), m)))
        assertEquals(1, e.ephemeral.size)
    }

    @Test
    fun `unread counts adjust when history isn't loaded back to the read marker`() {
        val (store, rec) = recordedStore(r)
        val conv = r.snapshot.conversations.first().copy(lastN = 120, unread = 30,
            members = r.snapshot.conversations.first().members.map { if (it.addr == r.asha) it.copy(readN = 90) else it })
        store.bootstrap(r.snapshot.copy(conversations = listOf(conv), messages = emptyMap()))
        val e = store.entry(conv.id)!!
        store.addHistory(conv.id, (100L..120L).map { n ->
            Message(id = "m_$n", conv = conv.id, n = n, from = From(r.bob), ts = Ts(recv = "2026-12-14T19:00:00Z"))
        }, more = true)
        // Messages 91–99 aren't loaded, so the server's count stands and is adjusted, not recounted.
        assertEquals(30, e.unread)
        store.upsertMessage(Message(id = "m_121", conv = conv.id, n = 121, from = From(r.bob), ts = Ts(recv = "2026-12-14T19:01:00Z")))
        assertEquals(31, e.unread)
        // Our marker moving, but not into what's loaded, can't be counted locally: ask for a fresh list.
        store.markReadLocal(e, 95)
        assertTrue("refreshList" in rec.log)
        // Into what's loaded: now the count is exact (111–121).
        store.markReadLocal(e, 110)
        assertEquals(11, e.unread)
        // Reading to the end is 0 for sure.
        store.markReadLocal(e, 121)
        assertEquals(0, e.unread)
    }

    @Test
    fun `call events are passed on for the calls pass`() {
        val (store, rec) = recordedStore(r)
        store.applyEvents(listOf(Event(seq = 9_100, type = "call.started", conv = r.direct, data = buildJsonObject { put("id", "k_1") })))
        assertTrue("call call.started" in rec.log)
    }

    @Test
    fun `a reply quote that isn't loaded is fetched once`() {
        val (store, rec) = recordedStore(r)
        val e = store.entry(r.direct)!!
        assertEquals(ChatStore.Quote.Loading, store.quote(e, "m_elsewhere"))
        store.quote(e, "m_elsewhere")
        assertEquals(1, rec.log.count { it == "quote m_elsewhere" })
        store.setQuote("m_elsewhere", null)
        assertEquals(ChatStore.Quote.Missing, store.quote(e, "m_elsewhere"))
        assertNotNull(store.quote(e, e.messages.first().id) as? ChatStore.Quote.Loaded)
    }

    @Test
    fun `a voicemail's words arrive after it, quietly`() {
        val (store, rec) = recordedStore(r)
        val vm = """"id":"m_vm","conv":"${r.direct}","n":50,"from":{"addr":"${r.bob}"},"type":"msg.file","voicemail":{"seconds":4}"""
        fun event(type: String, json: String) = store.applyEvents(listOf(com.amolven.homewren.core.api.Event(store.lastSeq + 1, type, r.direct, data = com.amolven.homewren.core.api.Hfcp.json.parseToJsonElement(json))))
        event("msg.new", "{$vm}")
        val unread = store.entry(r.direct)!!.unread
        rec.log.clear()
        event("msg.transcript", """{$vm,"transcript":{"text":"Call me when you're home","lang":"en"}}""")
        assertEquals("Call me when you're home", store.entry(r.direct)!!.message("m_vm")?.transcript?.text)
        assertEquals(unread, store.entry(r.direct)!!.unread)
        assertTrue(rec.log.none { it.startsWith("message msg.new") }, "nothing to notify about: ${rec.log}")
    }

    @Test
    fun `a message of mine that the server sent later doesn't mark the chat read`() {
        val (store, _) = recordedStore(r)
        val e = store.entry(r.direct)!!
        store.upsertMessage(Message("m_1", conv = r.direct, n = 50, from = From(r.bob), type = Message.TYPE_TEXT), live = true, kind = "msg.new")
        assertEquals(1, e.unread)
        store.upsertMessage(Message("m_2", conv = r.direct, n = 51, from = From(r.me.addr, r.device), txn = "later:x"), live = true, kind = "msg.new")
        assertEquals(1, e.unread)
        store.upsertMessage(Message("m_3", conv = r.direct, n = 52, from = From(r.me.addr, r.device), txn = "typed"), live = true, kind = "msg.new")
        assertEquals(0, e.unread)
    }

    @Test
    fun `why a message wasn't sent, in one sentence`() {
        assertEquals("Not sent. Tap to retry", com.amolven.homewren.core.text.Texts.notSent(null))
        assertEquals("Not sent: The file is too big. Tap to retry", com.amolven.homewren.core.text.Texts.notSent("The file is too big."))
    }
}
