package com.amolven.homewren.core.state

import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.NetworkInfo
import com.amolven.homewren.core.api.Upload
import com.amolven.homewren.core.api.networks
import com.amolven.homewren.core.api.originNet

/** How the connection to the server stands, for the banner at the top of the app. */
enum class ConnState { Offline, Connecting, Live, Polling }

/**
 * One of our sends on its way (web: Pending). Shown at once; retried with the same [txn] until the server has it,
 * then replaced by the server's copy, matched by this device and [txn] (§6.5).
 */
data class Pending(
    val txn: String,
    val conv: String,
    val type: String,
    val text: String?,
    val replyTo: String?,
    val persist: Boolean,
    val sent: String,
    val upload: Upload? = null,
    /** Multiple files on a single message (up to 20, §6.6). */
    val uploads: List<Upload> = emptyList(),
    /** A local URI the UI can show while the file uploads (content://…). */
    val previewUri: String? = null,
    val previewIsImage: Boolean = false,
    /** Local previews (uri to isImage) when sending multiple attachments. */
    val previewUris: List<Pair<String, Boolean>> = emptyList(),
    val fileRef: FileRef? = null,
    val fileRefs: List<FileRef> = emptyList(),
    /** The unanswered call this file is a message for (§6.9). */
    val voicemail: com.amolven.homewren.core.api.Voicemail? = null,
    val status: Status = Status.Sending,
    val error: String? = null,
    val attempt: Int = 0,
) {
    enum class Status { Sending, Retrying, Failed }

    val allUploads: List<Upload> get() = uploads.ifEmpty { listOfNotNull(upload) }
    val allFileRefs: List<FileRef> get() = fileRefs.ifEmpty { listOfNotNull(fileRef) }
    val fileName: String? get() = upload?.name ?: uploads.firstOrNull()?.name
}

/**
 * Everything the app knows about one conversation. Mutable, and only ever touched on the store's thread
 * ([ChatStore] is single-threaded by design); screens read it after the store's version changes.
 */
class Entry internal constructor(info: Conversation) {
    /** The conversation, without the list-only fields (those live in [unread] and [lastMessage]). */
    var info: Conversation = info.copy(lastMessage = null, unread = null)
        internal set
    internal val msgs = HashMap<String, Message>()
    internal var sorted: List<Message>? = null

    /** True while older messages may exist on the server. */
    var hasMore: Boolean = info.lastN > 0
        internal set
    var loadingOlder: Boolean = false
        internal set

    /** Disappearing (persist:false) messages seen while the app ran: never stored anywhere (§6.5). */
    var ephemeral: List<Message> = emptyList()
        internal set
    internal val arrived = HashMap<String, Long>()

    var pending: List<Pending> = emptyList()
        internal set

    /** Canonical address → when their typing indicator expires (ms). */
    internal val typing = HashMap<String, Long>()

    var unread: Int = 0
        internal set
    var lastMessage: Message? = null
        internal set

    /** The pinned messages as fetched ([ChatStore.setPinned]): they may be older than what is loaded. */
    internal val pinnedMsgs = HashMap<String, Message>()

    /** The pinned messages I can read, newest pin first; ones from before I joined aren't here (§6.14). */
    val pinned: List<Message> get() = info.pins.mapNotNull { msgs[it] ?: pinnedMsgs[it] }.filter { !it.deleted }

    /** Bumped on every change, so the cache rewrites only conversations that changed. */
    var rev: Long = 0
        internal set

    /** The composer's state, kept while the app runs. */
    var draft: String = ""
    var ephemeralMode: Boolean = false

    internal var readInflight: Boolean = false

    val id: String get() = info.id
    val isGroup: Boolean get() = info.isGroup

    /** Loaded persisted messages, ascending by n. */
    val messages: List<Message>
        get() = sorted ?: msgs.values.sortedBy { it.n }.also { sorted = it }

    fun message(id: String): Message? = msgs[id] ?: ephemeral.firstOrNull { it.id == id }

    internal fun lowestN(): Long? = messages.firstOrNull()?.n
}

/** The other networks this chat reaches (Features.kt); recent messages' `origin.net` only when nothing else says. */
fun Entry.networks(): List<NetworkInfo> = info.networks(messages.takeLast(30).map { it.originNet() })
