package com.amolven.homewren.core.state

import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.text.Texts

/**
 * Which message notifications should be showing, per conversation; the app draws them (MessagingStyle). Pure
 * bookkeeping, fed from the store's listener:
 *
 * - a new message from someone else adds a line, unless that conversation is on screen ([onScreen]) or the message
 *   is already read (an old event replayed after reconnecting);
 * - edits change the line, deletes remove it;
 * - our read marker moving (here or on another device, `read.updated`) removes the lines it covers;
 * - a voicemail joins the missed call it was left for: one line and one alert, not two (§6.9);
 * - only missed calls notify among call log messages; disappearing messages say only that one came, so their
 *   text is never kept in the notification shade.
 *
 * After each batch the app calls [drain] and shows (or cancels) the conversations that changed.
 */
class NotificationTracker(private val store: ChatStore) {
    data class Line(
        val id: String,
        val n: Long,
        val senderAddr: String,
        val senderName: String,
        val text: String,
        val at: Long,
        val ephemeral: Boolean,
        /** The missed call this line is about. */
        val call: String? = null,
    )

    /** [update]: the news joined a line already shown, so no new alert. */
    data class Thread(val conv: String, val title: String, val group: Boolean, val lines: List<Line>, val update: Boolean = false)

    /** The conversation on screen right now (app in front, chat open), or null. */
    var onScreen: String? = null
        set(value) {
            field = value
            if (value != null) clear(value)
        }

    private val threads = LinkedHashMap<String, MutableList<Line>>()
    private val dirty = LinkedHashSet<String>()
    /** Conversations with news that calls for an alert since the last [drain]. */
    private val alerts = HashSet<String>()

    fun message(e: Entry, m: Message, kind: String) {
        val lines = threads[e.id]
        if (kind == "msg.deleted" || m.deleted) {
            if (lines != null && lines.removeAll { it.id == m.id }) dirty += e.id
            return
        }
        if (kind == "msg.edited") {
            val i = lines?.indexOfFirst { it.id == m.id } ?: -1
            // A vote or a ticked item changes the message, not what its line says.
            if (i >= 0 && lines!![i].text != text(m)) {
                lines[i] = lines[i].copy(text = text(m))
                dirty += e.id
            }
            return
        }
        if (store.isMe(m.from.addr) || e.id == onScreen) return
        if (m.persist && m.n <= store.myReadN(e)) return
        if (m.isCall && !Calls.line(m, store::isMe).missed) return
        val list = threads.getOrPut(e.id) { mutableListOf() }
        if (list.any { it.id == m.id }) return
        val joined = m.voicemail?.let { v -> list.indexOfFirst { it.call != null && it.call == v.call } } ?: -1
        if (joined >= 0) {
            list[joined] = list[joined].copy(id = m.id, n = m.n, text = "${list[joined].text} · ${text(m)}", call = null)
            dirty += e.id
            return
        }
        list += Line(
            id = m.id, n = m.n, senderAddr = m.from.addr, senderName = store.nameIn(e, m.from.addr), text = text(m),
            at = if (m.persist) com.amolven.homewren.core.text.Times.millis(m.ts.recv) else store.arrivedAt(e, m), ephemeral = !m.persist, call = m.call?.id,
        )
        while (list.size > MAX_LINES) list.removeAt(0)
        dirty += e.id
        alerts += e.id
    }

    /** Our read marker in [conv] is now [n]: everything up to it is read, and disappearing lines go too. */
    fun read(conv: String, n: Long) {
        val lines = threads[conv] ?: return
        if (lines.removeAll { it.ephemeral || it.n <= n }) dirty += conv
    }

    fun clear(conv: String) {
        if (threads.remove(conv) != null) dirty += conv
    }

    fun clearAll() {
        dirty += threads.keys
        threads.clear()
    }

    /** The current lines of [conv], for redrawing its notification (after an inline reply, say). */
    fun thread(conv: String): Thread? {
        val lines = threads[conv]?.takeIf { it.isNotEmpty() } ?: return null
        val e = store.entry(conv) ?: return null
        return Thread(conv, store.title(e), e.isGroup, lines.toList())
    }

    /** Conversations whose notification changed since the last call: the thread to show, or null to cancel. */
    fun drain(): List<Pair<String, Thread?>> {
        val out = dirty.map { it to thread(it)?.copy(update = it !in alerts) }
        dirty.clear()
        alerts.clear()
        for ((conv, t) in out) if (t == null) threads.remove(conv)
        return out
    }

    private fun text(m: Message): String = if (!m.persist) "Sent a disappearing message" else store.preview(m)

    companion object {
        const val MAX_LINES = 7
    }
}
