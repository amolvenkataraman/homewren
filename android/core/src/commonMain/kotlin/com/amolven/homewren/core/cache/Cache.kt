package com.amolven.homewren.core.cache

import com.amolven.homewren.core.api.BlockedHosts
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.Pending
import kotlinx.serialization.Serializable

/**
 * The last sync as kept on the phone, so the app opens at once and offline (§1: a client MAY drop its cache at any
 * time and rebuild from the server). One small head file ([Head]) plus one file per conversation ([Conv]); the
 * app does the file I/O. Disappearing messages are never kept. Text sends still on their way are kept apart, in an
 * [Outbox] written as soon as they change, so a send survives the app being killed: on the next start it goes again
 * with the same txn, which the server deduplicates (§7).
 *
 * Consistency: conversation files are written first and the head (with the event position) last, so the head's
 * [Head.lastSeq] is never ahead of what the conversation files hold. Replaying events the files already reflect is
 * harmless: messages are upserted by id.
 */
object Cache {
    const val VERSION = 1

    @Serializable
    data class Head(
        val v: Int = VERSION,
        val me: User,
        val deviceId: String,
        val discovery: Discovery,
        val lastSeq: Long,
        val convs: List<String>,
        /** Calls in progress as of [lastSeq]; later `call.*` events update or end them. */
        val calls: List<Call> = emptyList(),
        /** The server's third-party list as last fetched (§5.4), so it is enforced before the first refresh too. */
        val blocked: BlockedHosts? = null,
    )

    @Serializable
    data class Conv(
        val info: Conversation,
        val messages: List<Message> = emptyList(),
        val lastMessage: Message? = null,
        val hasMore: Boolean = true,
        val unread: Int = 0,
    )

    /** A text send not yet on the server: everything needed to send it again with the same [txn]. */
    @Serializable
    data class PendingText(
        val txn: String,
        val conv: String,
        val text: String,
        val replyTo: String? = null,
        val sent: String,
        /** The server refused it: kept to show with Retry, never sent again by itself. */
        val failed: Boolean = false,
    )

    /** The sends of one signed-in device ([deviceId]) still on their way. */
    @Serializable
    data class Outbox(val v: Int = VERSION, val deviceId: String, val sends: List<PendingText> = emptyList())

    /**
     * The text sends in [store] not yet on the server, oldest first. Files (their bytes are a local URI that may be
     * gone) and disappearing messages (never kept, §6.5) aren't.
     */
    fun pendingTexts(store: ChatStore): List<PendingText> =
        store.conversations().flatMap { it.pending }
            .filter { it.type == Message.TYPE_TEXT && it.persist && it.upload == null && !it.text.isNullOrEmpty() }
            .sortedBy { it.sent }
            .map { PendingText(it.txn, it.conv, it.text!!, it.replyTo, it.sent, failed = it.status == Pending.Status.Failed) }

    fun encodeOutbox(o: Outbox): String = Hfcp.json.encodeToString(Outbox.serializer(), o)
    fun decodeOutbox(text: String): Outbox? = runCatching { Hfcp.json.decodeFromString(Outbox.serializer(), text) }.getOrNull()?.takeIf { it.v == VERSION }

    fun head(store: ChatStore): Head? {
        val me = store.me ?: return null
        val disc = store.discovery ?: return null
        if (!store.ready) return null
        return Head(me = me, deviceId = store.deviceId, discovery = disc, lastSeq = store.lastSeq, convs = store.conversations().map { it.id }, calls = store.calls(), blocked = ThirdPartyList.app.server)
    }

    fun conv(store: ChatStore, id: String, keep: Int = 50): Conv? {
        val e = store.entry(id) ?: return null
        val r = store.forCache(e, keep)
        return Conv(r.info, r.messages, r.lastMessage, r.hasMore, r.unread)
    }

    fun encodeHead(h: Head): String = Hfcp.json.encodeToString(Head.serializer(), h)
    fun encodeConv(c: Conv): String = Hfcp.json.encodeToString(Conv.serializer(), c)

    /** Null when the text doesn't read (an older or newer app wrote it): the app then syncs from scratch. */
    fun decodeHead(text: String): Head? = runCatching { Hfcp.json.decodeFromString(Head.serializer(), text) }.getOrNull()?.takeIf { it.v == VERSION }
    fun decodeConv(text: String): Conv? = runCatching { Hfcp.json.decodeFromString(Conv.serializer(), text) }.getOrNull()

    /** Puts a kept head and its conversations back into [store]. */
    fun restore(store: ChatStore, head: Head, convs: List<Conv>) {
        head.blocked?.let(ThirdPartyList.app::setServer)
        store.setIdentity(head.me, head.deviceId, head.discovery)
        store.restore(head.lastSeq, convs.map { ChatStore.Restored(it.info, it.messages, it.lastMessage, it.hasMore, it.unread) }, head.calls)
    }
}
