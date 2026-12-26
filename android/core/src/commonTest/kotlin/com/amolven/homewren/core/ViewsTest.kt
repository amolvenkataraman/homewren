package com.amolven.homewren.core

import com.amolven.homewren.core.api.Body
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.From
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Ts
import com.amolven.homewren.core.cache.Cache
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.NotificationTracker
import com.amolven.homewren.core.state.Pending
import com.amolven.homewren.core.state.Timeline
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.datetime.TimeZone
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** What the screens and notifications are built from: the chat's rows, the notification lines, the cache. */
class ViewsTest {
    private val r = Recorded.load()
    private val zone = TimeZone.UTC

    private fun text(id: String, n: Long, from: String, at: String, body: String = id) =
        Message(id = id, conv = r.direct, n = n, from = From(from), ts = Ts(recv = at), body = Body(body))

    @Test
    fun `rows group by sender, separate by time and day, and say seen`() {
        val (store, _) = recordedStore(r)
        val e = store.entry(r.direct)!!
        // n=1 is ours at 19:10:55 on 14 Dec (from the snapshot).
        store.addHistory(r.direct, listOf(), more = false)
        listOf(
            text("a", 2, r.asha, "2026-12-14T19:11:30Z"),
            text("b", 3, r.bob, "2026-12-14T19:12:00Z"),
            text("c", 4, r.bob, "2026-12-14T19:13:00Z"),
            text("d", 5, r.bob, "2026-12-14T19:40:00Z"), // 27 min later: a time label
            text("e", 6, r.asha, "2026-12-15T00:10:00Z"), // the next day
        ).forEach(store::upsertMessage)
        // Bob read up to our "a".
        store.applyEvents(listOf(Event(seq = store.lastSeq + 1, type = "read.updated", conv = r.direct, data = buildJsonObject { put("addr", r.bob); put("n", 2) })))
        store.addPending(Pending(txn = "p1", conv = r.direct, type = Message.TYPE_TEXT, text = "on its way", replyTo = null, persist = true, sent = "x"))

        val rows = Timeline.rows(store, e, zone)
        val shape = rows.map {
            when (it) {
                is Timeline.Separator -> "|"
                is Timeline.MessageRow -> buildString {
                    append(it.message.id)
                    if (it.first) append("<")
                    if (it.last) append(">")
                    if (it.seen.isNotEmpty()) append("[${it.seen}]")
                }
                is Timeline.PendingRow -> "p" + (if (it.first) "<" else "") + (if (it.last) ">" else "")
            }
        }
        // 1 and a are one run of ours; "Seen" ends it under a. b and c are Bob's run; d is after a gap; e is the next day
        // and the pending send joins its run.
        val first = e.messages.first().id
        assertEquals(listOf("|", "$first<", "a>[Seen]", "b<", "c>", "|", "d<>", "|", "e<", "p>"), shape)
    }

    @Test
    fun `group rows show the sender's name at the start of each run`() {
        val (store, _) = recordedStore(r)
        store.applyEvents(r.events.events)
        val group = store.conversations().first { it.isGroup }
        val row = Timeline.rows(store, group, zone).filterIsInstance<Timeline.MessageRow>().single()
        assertTrue(row.showName)
        assertEquals("Carol", store.nameIn(group, row.message.from.addr))
    }

    private fun tracked(store: ChatStore): NotificationTracker {
        val tracker = NotificationTracker(store)
        store.listener = object : com.amolven.homewren.core.state.ChatListener {
            override fun onMessage(entry: com.amolven.homewren.core.state.Entry, message: Message, kind: String) = tracker.message(entry, message, kind)
            override fun onRead(conv: String, addr: String, n: Long, mine: Boolean) { if (mine) tracker.read(conv, n) }
        }
        return tracker
    }

    @Test
    fun `notifications follow new messages, reads, edits and deletes`() {
        val (store, _) = recordedStore(r)
        val tracker = tracked(store)
        store.applyEvents(r.eventsUntil("reaction.added"))
        // Our own message doesn't notify; Bob's first does; his second arrives already deleted. (Recorded events
        // carry the message as it is when served (§8), so Bob's first already reads as edited.)
        val first = tracker.drain().single()
        assertEquals(r.direct, first.first)
        assertEquals(listOf("Bob" to "Sure, see you at 7"), first.second!!.lines.map { it.senderName to it.text })
        assertEquals("Bob", first.second!!.title)

        val edited = r.message("msg.edited")
        store.upsertMessage(edited.copy(body = edited.body!!.copy(text = "Edited again")), live = true, kind = "msg.edited")
        assertEquals("Edited again", tracker.drain().single().second!!.lines.single().text)

        // Read on another device: the notification goes.
        store.applyEvents(r.events.events.dropWhile { it !== r.event("msg.edited") }.drop(1).takeWhile { it !== r.event("read.updated") }
            .filter { it.conv == r.direct } + r.event("read.updated"))
        assertEquals(listOf(r.direct to null), tracker.drain())
    }

    @Test
    fun `group notifications name the sender, and none while the chat is on screen`() {
        val (store, _) = recordedStore(r)
        val tracker = tracked(store)
        store.applyEvents(r.eventsUntil("conv.updated"))
        val group = tracker.drain().mapNotNull { it.second }.single { it.group }
        assertEquals("Family", group.title)
        assertEquals("Carol" to "Hi all", group.lines.single().let { it.senderName to it.text })

        tracker.onScreen = group.conv
        assertEquals(listOf(group.conv to null), tracker.drain())
        store.upsertMessage(text("live", 99, r.bob, "2026-12-14T20:00:00Z").copy(conv = group.conv), live = true)
        assertTrue(tracker.drain().isEmpty())
        tracker.onScreen = null
        store.upsertMessage(text("later", 100, r.bob, "2026-12-14T20:01:00Z").copy(conv = group.conv), live = true)
        assertEquals("later", tracker.drain().single().second!!.lines.single().text)
    }

    @Test
    fun `disappearing messages notify without their text`() {
        val (store, _) = recordedStore(r)
        val tracker = NotificationTracker(store)
        val e = store.entry(r.direct)!!
        tracker.message(e, text("eph", 0, r.bob, "2026-12-14T20:00:00Z", "secret").copy(persist = false), "msg.new")
        val line = tracker.drain().single().second!!.lines.single()
        assertEquals("Sent a disappearing message", line.text)
        assertTrue(line.ephemeral)
        tracker.read(r.direct, 1)
        assertNull(tracker.drain().single().second)
    }

    @Test
    fun `the cache round-trips and resumes from its event position`() {
        val (store, _) = recordedStore(r)
        store.applyEvents(r.eventsUntil("read.updated"))
        store.addPending(Pending(txn = "p1", conv = r.direct, type = Message.TYPE_TEXT, text = "x", replyTo = null, persist = true, sent = "x"))
        val head = Cache.decodeHead(Cache.encodeHead(Cache.head(store)!!))!!
        val convs = head.convs.map { Cache.decodeConv(Cache.encodeConv(Cache.conv(store, it)!!))!! }

        val restored = ChatStore()
        Cache.restore(restored, head, convs)
        assertEquals(store.lastSeq, restored.lastSeq)
        assertEquals(store.conversations().map { it.id }, restored.conversations().map { it.id })
        val e = restored.entry(r.direct)!!
        assertEquals(store.entry(r.direct)!!.messages, e.messages)
        assertEquals(1, e.unread)
        assertTrue(e.pending.isEmpty()) // pending sends are never kept
        assertEquals("Asha Rao", restored.me?.displayName)

        // Following on from the kept position gives the same state as never having stopped.
        val rest = r.events.events.dropWhile { it !== r.event("read.updated") }
        restored.applyEvents(rest)
        store.applyEvents(rest)
        assertEquals(store.conversations().map { it.id to it.unread }, restored.conversations().map { it.id to it.unread })
        assertNull(Cache.decodeHead("{\"v\":999}"))
    }

    @Test
    fun `the cache keeps only the newest messages and says there are more`() {
        val (store, _) = recordedStore(r)
        (2L..80L).forEach { store.upsertMessage(text("m$it", it, r.bob, "2026-12-14T19:20:00Z")) }
        val kept = Cache.conv(store, r.direct, keep = 50)!!
        assertEquals(50, kept.messages.size)
        assertEquals(31L, kept.messages.first().n)
        assertTrue(kept.hasMore)
        assertNotNull(Hfcp.json.encodeToString(Cache.Conv.serializer(), kept))
    }
}

class FileNamesTest {
    private fun name(n: String?, mime: String? = "application/pdf") = com.amolven.homewren.core.text.FileNames.safe(com.amolven.homewren.core.api.FileRef("f_1", mime, name = n))

    @Test
    fun a_sender_s_file_name_is_only_a_name() {
        assertEquals("bill.pdf", name("bill.pdf"))
        assertEquals("passwd", name("../../etc/passwd"))
        assertEquals("a.pdf", name("C:\\temp\\a.pdf"))
        assertEquals("hidden", name(".hidden"))
        assertEquals("f_1.pdf", name(null))
        assertEquals("f_1", name("..", "application/vnd.x"))
        val long = name("x".repeat(300) + ".pdf")
        assertEquals(120, long.length)
        assertEquals("pdf", long.substringAfterLast('.'))
    }
}
