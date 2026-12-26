package com.amolven.homewren.core.state

import com.amolven.homewren.core.api.Feature
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.has
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone

/**
 * The rows of a chat, oldest first (web: ChatView's rows). Stored messages ascending by n, this session's
 * disappearing ones merged in by time, our pending sends at the end. Consecutive messages from one sender within
 * [RUN_GAP_MS] form a run (only the first shows the name, only the last the tail and avatar); a time label separates
 * messages more than [SEPARATOR_GAP_MS] apart or on different days. "Seen" / "Seen by …" goes under the last loaded
 * message each other member has read (not their own).
 */
object Timeline {
    const val RUN_GAP_MS = 3 * 60 * 1000L
    const val SEPARATOR_GAP_MS = 15 * 60 * 1000L

    sealed interface Row {
        val key: String
    }

    data class Separator(override val key: String, val at: Instant) : Row

    data class MessageRow(
        override val key: String,
        val message: Message,
        val mine: Boolean,
        val first: Boolean,
        val last: Boolean,
        val showName: Boolean,
        /** "Seen", "Seen by Asha, Dad", or empty. */
        val seen: String,
    ) : Row

    data class PendingRow(override val key: String, val pending: Pending, val first: Boolean, val last: Boolean) : Row

    fun rows(store: ChatStore, e: Entry, zone: TimeZone): List<Row> {
        val persisted = e.messages
        val eph = e.ephemeral.sortedBy { store.arrivedAt(e, it) }
        fun time(m: Message): Long = if (m.persist) com.amolven.homewren.core.text.Times.millis(m.ts.recv) else store.arrivedAt(e, m)

        val merged = ArrayList<Message>(persisted.size + eph.size)
        var j = 0
        for (m in persisted) {
            while (j < eph.size && time(eph[j]) < time(m)) merged += eph[j++]
            merged += m
        }
        while (j < eph.size) merged += eph[j++]

        // "Seen by": under the last loaded message each other member has read, skipping their own messages. Only
        // where everyone supports read receipts (features, §6.2).
        val seenAt = HashMap<Long, MutableList<String>>()
        val receipts = e.info.has(Feature.Read)
        for (member in e.info.members) {
            if (!receipts || store.isMe(member.addr) || member.readN <= 0) continue
            var target: Message? = null
            for (m in persisted) {
                if (m.n > member.readN) break
                target = m
            }
            val t = target ?: continue
            if (store.same(t.from.addr, member.addr)) continue
            seenAt.getOrPut(t.n) { mutableListOf() } += member.displayName.ifBlank { Addresses.localpart(member.addr) }
        }

        val rows = ArrayList<Row>()
        val group = e.isGroup
        var prev: Message? = null
        for (m in merged) {
            val t = time(m)
            val pt = prev?.let(::time) ?: 0L
            val sep = prev == null || t - pt > SEPARATOR_GAP_MS ||
                !com.amolven.homewren.core.text.Times.sameDay(Instant.fromEpochMilliseconds(t), Instant.fromEpochMilliseconds(pt), zone)
            if (sep && t > 0) rows += Separator("sep-${m.id}", Instant.fromEpochMilliseconds(t))
            val p = prev
            val sameRun = !sep && p != null && !p.isCall && !m.isCall && store.same(p.from.addr, m.from.addr) && t - pt < RUN_GAP_MS
            val mine = store.isMe(m.from.addr)
            val names = if (m.persist) seenAt[m.n] else null
            val seen = when {
                names == null -> ""
                group -> "Seen by ${names.joinToString(", ")}"
                else -> "Seen"
            }
            rows += MessageRow(
                key = if (m.persist) m.id else "e-${m.id}",
                message = m, mine = mine, first = !sameRun, last = true,
                showName = group && !mine && !sameRun && !m.isCall, seen = seen,
            )
            prev = m
        }
        for (p in e.pending) rows += PendingRow("p-${p.txn}", p, first = true, last = true)

        // Fix up first/last within runs (pending rows join a run of our own messages).
        for (i in rows.indices) {
            val r = rows[i]
            if (r is Separator) continue
            val next = rows.getOrNull(i + 1)
            val before = rows.getOrNull(i - 1)
            val fixed: Row = when (r) {
                is PendingRow -> {
                    val first = !(before is MessageRow && before.mine && !before.message.isCall && before.seen.isEmpty() || before is PendingRow)
                    val joins = next is PendingRow
                    r.copy(first = first, last = !joins)
                }
                is MessageRow -> {
                    val joins = when (next) {
                        is MessageRow -> !next.first
                        is PendingRow -> r.mine && !r.message.isCall
                        else -> false
                    }
                    // A "seen" line under a bubble ends its run visually.
                    r.copy(last = !joins || r.seen.isNotEmpty())
                }
                else -> r
            }
            rows[i] = fixed
        }
        return rows
    }
}
