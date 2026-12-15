package com.amolven.hcp.core.cache

import com.amolven.hcp.core.api.BlockedHosts
import com.amolven.hcp.core.api.Call
import com.amolven.hcp.core.net.ThirdPartyList
import com.amolven.hcp.core.api.Conversation
import com.amolven.hcp.core.api.Discovery
import com.amolven.hcp.core.api.Hcp
import com.amolven.hcp.core.api.Message
import com.amolven.hcp.core.api.User
import com.amolven.hcp.core.state.ChatStore
import kotlinx.serialization.Serializable

/**
 * The last sync as kept on the phone, so the app opens at once and offline (§1: a client MAY drop its cache at any
 * time and rebuild from the server). One small head file ([Head]) plus one file per conversation ([Conv]); the
 * app does the file I/O. Disappearing messages and pending sends are never kept.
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

    fun encodeHead(h: Head): String = Hcp.json.encodeToString(Head.serializer(), h)
    fun encodeConv(c: Conv): String = Hcp.json.encodeToString(Conv.serializer(), c)

    /** Null when the text doesn't read (an older or newer app wrote it): the app then syncs from scratch. */
    fun decodeHead(text: String): Head? = runCatching { Hcp.json.decodeFromString(Head.serializer(), text) }.getOrNull()?.takeIf { it.v == VERSION }
    fun decodeConv(text: String): Conv? = runCatching { Hcp.json.decodeFromString(Conv.serializer(), text) }.getOrNull()

    /** Puts a kept head and its conversations back into [store]. */
    fun restore(store: ChatStore, head: Head, convs: List<Conv>) {
        head.blocked?.let(ThirdPartyList.app::setServer)
        store.setIdentity(head.me, head.deviceId, head.discovery)
        store.restore(head.lastSeq, convs.map { ChatStore.Restored(it.info, it.messages, it.lastMessage, it.hasMore, it.unread) }, head.calls)
    }
}
