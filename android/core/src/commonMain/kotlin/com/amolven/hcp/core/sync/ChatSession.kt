package com.amolven.hcp.core.sync

import com.amolven.hcp.core.Lock
import com.amolven.hcp.core.text.now
import com.amolven.hcp.core.text.nowMillis
import kotlin.concurrent.Volatile
import com.amolven.hcp.core.api.FileRef
import com.amolven.hcp.core.api.Hcp
import com.amolven.hcp.core.api.HcpApi
import com.amolven.hcp.core.api.HcpException
import com.amolven.hcp.core.api.Message
import com.amolven.hcp.core.api.ReactionChange
import com.amolven.hcp.core.api.Upload
import com.amolven.hcp.core.api.isNetwork
import com.amolven.hcp.core.api.isRetryable
import com.amolven.hcp.core.api.userMessage
import com.amolven.hcp.core.state.ChatStore
import com.amolven.hcp.core.state.Entry
import com.amolven.hcp.core.state.Pending
import com.amolven.hcp.core.state.StoreEffects
import com.amolven.hcp.core.text.Texts
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.coroutines.CoroutineContext

/**
 * One signed-in device's chat: the [store], the [sync] engine that keeps it current, and everything the person does
 * that writes to the server (web: actions.ts). Network work runs in [scope] (cancelled at sign-out); every store
 * call runs in [storeContext], the store's one thread.
 *
 * Sending: every send gets a fresh txn and shows as pending at once. On a network failure (or a 5xx) it is retried
 * with the same txn, which the server deduplicates (§7), until it lands or is discarded; other errors mark it
 * failed. The server's copy replaces the pending one, matched by this device and the txn (§6.5).
 */
class ChatSession(
    val api: HcpApi,
    val store: ChatStore,
    val scope: CoroutineScope,
    private val storeContext: CoroutineContext,
    onAuthError: (HcpException) -> Unit,
    timing: SyncEngine.Timing = SyncEngine.Timing(),
    /** How a failure is worded for a person; the host is the server's. */
    private val host: String = "the server",
) : StoreEffects {
    val sync = SyncEngine(api, store, scope, storeContext, onAuthError, timing)

    init {
        store.effects = this
    }

    private suspend fun <T> onStore(block: () -> T): T = withContext(storeContext) { block() }

    // ---------------------------------------------------------------- loading

    /** Rebuilds everything from `GET /me` and `GET /sync` (a new or wiped device). */
    suspend fun bootstrap() {
        val me = api.me()
        val snapshot = api.sync(50)
        onStore {
            store.updateMe(me)
            store.bootstrap(snapshot)
        }
        loadRequests()
        loadLines()
    }

    /**
     * Fetches the server's third-party list (§5.4) into [refused], which enforces it with the built-in one as a
     * union. The app calls this after sign-in and on every reconnect; the list is also kept in the cache.
     */
    suspend fun refreshBlockedHosts(refused: com.amolven.hcp.core.net.ThirdPartyList = com.amolven.hcp.core.net.ThirdPartyList.app) {
        refused.setServer(api.blockedHosts())
    }

    /** Reads `/me` again (name, avatar). */
    suspend fun refreshMe() {
        val me = api.me()
        onStore { store.updateMe(me) }
    }

    /** `GET /presence` into the store (the WebSocket's `presence.snapshot` does the same once live). */
    suspend fun refreshPresence() {
        val p = api.presence()
        onStore { store.applyPresenceSnapshot(p) }
    }

    /** Sets your status (`PUT /me/status`) until [until] (null: until you change it); the store gets the answer. */
    suspend fun setStatus(status: com.amolven.hcp.core.state.OwnStatus, until: kotlinx.datetime.Instant?) {
        val me = api.setStatus(status.wire, if (status == com.amolven.hcp.core.state.OwnStatus.Auto) null else until?.toString())
        onStore { store.setMyPresence(me) }
    }

    private val lock = Lock()
    private val loading = HashSet<String>()

    override fun loadConversation(id: String) {
        if (!lock.withLock { loading.add(id) }) return
        scope.launch {
            try {
                val info = api.conversation(id)
                val needsMessages = onStore { store.mergeConv(info)?.messages?.isEmpty() == true }
                if (needsMessages) {
                    val page = api.history(id, limit = 50)
                    onStore { store.addHistory(id, page.messages, page.more) }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: HcpException) {
                if (e.status == 404) onStore { store.dropConv(id) }
            } catch (_: Exception) {
            } finally {
                lock.withLock { loading.remove(id) }
            }
        }
    }

    @Volatile private var listRefresh: Job? = null

    override fun refreshList() {
        listRefresh?.cancel()
        listRefresh = scope.launch {
            delay(500)
            runCatching {
                val list = api.conversations()
                onStore { list.forEach(store::mergeConv) }
            }
        }
    }

    @Volatile private var requestsLoad: Job? = null

    /** Pending message requests (§6.10); an older server without them leaves the list empty. */
    override fun loadRequests() {
        requestsLoad?.cancel()
        requestsLoad = scope.launch {
            delay(200)
            runCatching { api.requests() }.onSuccess { list -> onStore { store.setRequests(list) } }
        }
    }

    @Volatile private var linesLoad: Job? = null

    /** The lines I may call from (§10.11); an older server without them leaves the list empty. */
    override fun loadLines() {
        linesLoad?.cancel()
        linesLoad = scope.launch {
            delay(200)
            runCatching { api.myLines() }.onSuccess { list ->
                // Whose lines they are, and who may use mine: people here I may have no chat with yet.
                val strangers = list.flatMap { l -> l.people.map { it.addr } + l.owner }.any { !store.knowsName(it) }
                val users = if (strangers) runCatching { api.users("") }.getOrDefault(emptyList()) else emptyList()
                onStore {
                    store.learnNames(users)
                    store.setLines(list)
                }
            }
        }
    }

    /** Accepts a request ([allow] `addr`/`domain` also lets them in from now on); the conversation arrives by event. */
    suspend fun acceptRequest(conv: String, allow: String? = null) {
        val c = api.acceptRequest(conv, allow)
        onStore {
            store.mergeConv(c)
            store.setRequests(store.requests.filterNot { it.conv.id == conv })
        }
    }

    suspend fun declineRequest(conv: String) {
        api.declineRequest(conv)
        onStore { store.setRequests(store.requests.filterNot { it.conv.id == conv }) }
    }

    override fun fetchQuote(id: String) {
        scope.launch {
            try {
                val m = api.message(id)
                onStore { store.setQuote(id, m) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: HcpException) {
                onStore { if (e.status == 404) store.setQuote(id, null) else store.forgetQuote(id) }
            } catch (_: Exception) {
                onStore { store.forgetQuote(id) } // asked again on a later redraw
            }
        }
    }

    /** Pages backwards: `GET messages?before=<lowest n>&limit=50`. */
    suspend fun loadOlder(conv: String) {
        val before = onStore {
            val e = store.entry(conv) ?: return@onStore null
            if (e.loadingOlder || !e.hasMore) return@onStore null
            store.setLoadingOlder(e, true)
            e.messages.firstOrNull()?.n ?: Long.MAX_VALUE
        } ?: return
        try {
            val page = api.history(conv, before = before.takeIf { it != Long.MAX_VALUE }, limit = 50)
            onStore { store.addHistory(conv, page.messages, page.more) }
        } finally {
            onStore { store.entry(conv)?.let { if (it.loadingOlder) store.setLoadingOlder(it, false) } }
        }
    }

    /** Fetches one message again, e.g. because its signed media URLs expired (§6.6). */
    suspend fun refreshMessage(m: Message) {
        val fresh = api.message(m.id)
        onStore { store.upsertMessage(fresh.copy(conv = fresh.conv.ifBlank { m.conv })) }
    }

    /** One message by id, from the store or the server (for a notification about an event without content). */
    suspend fun message(id: String): Message? = runCatching { api.message(id) }.getOrNull()

    // ---------------------------------------------------------------- sending

    private val wakers = HashMap<String, Channel<Unit>>() // under lock
    private val sends = HashMap<String, Job>() // under lock

    /**
     * Sends a message: shown as pending at once, then retried with the same txn until the server has it. Must be
     * called on the store's thread. The job finishes when the message is on the server, failed, or discarded.
     */
    fun send(
        conv: String,
        text: String,
        replyTo: String? = null,
        persist: Boolean = true,
        upload: Upload? = null,
        previewUri: String? = null,
        previewIsImage: Boolean = false,
        voicemail: com.amolven.hcp.core.api.Voicemail? = null,
        txn: String = Texts.newTxn(),
    ): Job? {
        val trimmed = text.trim()
        if (trimmed.isEmpty() && upload == null) return null
        if (store.entry(conv) == null) return null
        val p = Pending(
            txn = txn, conv = conv, type = if (upload != null) Message.TYPE_FILE else Message.TYPE_TEXT,
            text = trimmed.ifEmpty { null }, replyTo = replyTo, persist = persist, sent = now().toString(),
            upload = upload, previewUri = previewUri, previewIsImage = previewIsImage, voicemail = voicemail,
        )
        store.addPending(p)
        return run(conv, txn)
    }

    /**
     * Puts sends kept from before the app stopped ([Cache.Outbox]) back as pending and sends them again with their own
     * txn: the server returns the original message if it already had it (§7). Failed ones come back failed, with
     * Retry. Must be called on the store's thread, once the store has its conversations; returns the ones placed
     * (sends to a conversation that is gone are dropped).
     */
    fun resume(sends: List<com.amolven.hcp.core.cache.Cache.PendingText>): List<com.amolven.hcp.core.cache.Cache.PendingText> {
        val placed = ArrayList<com.amolven.hcp.core.cache.Cache.PendingText>()
        for (s in sends) {
            if (store.entry(s.conv) == null) continue
            if (store.pending(s.conv, s.txn) != null) {
                placed += s
                continue
            }
            store.addPending(
                Pending(
                    txn = s.txn, conv = s.conv, type = Message.TYPE_TEXT, text = s.text, replyTo = s.replyTo, persist = true, sent = s.sent,
                    status = if (s.failed) Pending.Status.Failed else Pending.Status.Sending,
                    error = if (s.failed) "Not sent." else null,
                ),
            )
            if (!s.failed) run(s.conv, s.txn)
            placed += s
        }
        return placed
    }

    /** Retries a failed send now (same txn), or cuts a retry wait short. */
    fun retry(conv: String, txn: String) {
        val p = store.pending(conv, txn) ?: return
        if (p.status == Pending.Status.Failed) {
            store.updatePending(conv, txn) { it.copy(status = Pending.Status.Sending, error = null, attempt = 0) }
            run(conv, txn)
        } else {
            lock.withLock { wakers[txn] }?.trySend(Unit)
        }
    }

    fun discard(conv: String, txn: String) {
        lock.withLock { sends.remove(txn) }?.cancel()
        store.removePending(conv, txn)
    }

    private fun run(conv: String, txn: String): Job {
        val waker = lock.withLock { wakers.getOrPut(txn) { Channel(Channel.CONFLATED) } }
        val job = scope.launch {
            try {
                while (true) {
                    val p = onStore { store.pending(conv, txn) } ?: return@launch
                    try {
                        var ref = p.fileRef
                        val upload = p.upload
                        if (upload != null && ref == null) {
                            val limit = onStore { store.discovery?.limits?.uploadBytes }
                            if (limit != null && upload.size > limit) {
                                throw HcpException(413, "limit.upload_size", "That file is too big (the limit is ${limit / 1024 / 1024} MB).")
                            }
                            val stored = api.upload(upload)
                            ref = FileRef(id = stored.id, name = upload.name)
                            val kept = ref
                            onStore { store.updatePending(conv, txn) { it.copy(fileRef = kept) } }
                        }
                        val payload = buildJsonObject {
                            put("txn", txn)
                            put("type", p.type)
                            put("sent", p.sent)
                            p.text?.let { put("body", Hcp.json.encodeToJsonElement(com.amolven.hcp.core.api.Body.serializer(), Texts.makeBody(it))) }
                            p.replyTo?.let { put("reply_to", it) }
                            if (ref != null) put("files", JsonArray(listOf(buildJsonObject {
                                put("id", ref.id)
                                ref.name?.let { put("name", it) }
                            })))
                            p.voicemail?.let { put("voicemail", buildJsonObject { put("call", it.call); put("seconds", it.seconds) }) }
                            if (!p.persist) put("persist", false)
                        }
                        val m = api.send(conv, payload)
                        onStore {
                            store.removePending(conv, txn)
                            store.upsertMessage(m.copy(conv = m.conv.ifBlank { conv }))
                        }
                        return@launch
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        if (e is HcpException && e.signedOut) return@launch
                        // Network errors retry indefinitely; server errors a few times.
                        val again = e.isRetryable && (e.isNetwork || p.attempt < 5)
                        if (!again) {
                            onStore { store.updatePending(conv, txn) { it.copy(status = Pending.Status.Failed, error = e.userMessage(host)) } }
                            return@launch
                        }
                        val attempt = p.attempt + 1
                        onStore { store.updatePending(conv, txn) { it.copy(status = Pending.Status.Retrying, attempt = attempt) } }
                        val wait = minOf(30_000L, 1_000L shl minOf(attempt, 5))
                        withTimeoutOrNull(wait) { waker.receive() }
                        onStore { store.updatePending(conv, txn) { it.copy(status = Pending.Status.Sending) } }
                    }
                }
            } finally {
                lock.withLock {
                    wakers.remove(txn)
                    sends.remove(txn)
                }
            }
        }
        lock.withLock { if (job.isActive) sends[txn] = job }
        return job
    }

    // ---------------------------------------------------------------- other writes

    suspend fun edit(m: Message, text: String) {
        val r = api.edit(m.id, Texts.makeBody(text.trim()))
        onStore { store.upsertMessage(r.copy(conv = r.conv.ifBlank { m.conv })) }
    }

    suspend fun delete(m: Message) {
        val r = api.delete(m.id)
        onStore { store.upsertMessage(r.copy(conv = r.conv.ifBlank { m.conv })) }
    }

    /** Adds our reaction, or removes it if we already reacted with that key. */
    suspend fun toggleReaction(m: Message, key: String) {
        val mine = onStore { m.reactions[key].orEmpty().any(store::isMe) }
        api.react(m.id, key, add = !mine)
        onStore { store.me?.let { store.applyReaction(m.conv, ReactionChange(m.id, key, it.addr), !mine) } }
    }

    /** Posts our read marker if [n] is beyond it. */
    suspend fun markRead(conv: String, n: Long) {
        val go = onStore {
            val e = store.entry(conv) ?: return@onStore false
            if (n <= 0 || n <= store.myReadN(e) || e.readInflight) return@onStore false
            e.readInflight = true
            store.markReadLocal(e, n)
            true
        }
        if (!go) return
        try {
            api.markRead(conv, n)
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // The marker only moves forward; the next read posts it again.
        } finally {
            onStore { store.entry(conv)?.readInflight = false }
        }
    }

    /** Marks everything in [conv] read (the notification's "Mark read"). */
    suspend fun markAllRead(conv: String) {
        val n = onStore { store.entry(conv)?.let { store.lastMessage(it)?.n ?: it.info.lastN } } ?: return
        markRead(conv, n)
    }

    suspend fun createConversation(type: String, members: List<String>, title: String? = null): Entry? {
        val c = api.createConversation(type, members, title?.trim()?.takeIf { it.isNotEmpty() && type == "group" })
        val e = onStore { store.mergeConv(c) }
        if (e != null && onStore { e.messages.isEmpty() && e.info.lastN > 0 }) {
            val page = api.history(c.id, limit = 50)
            onStore { store.addHistory(c.id, page.messages, page.more) }
        }
        return e
    }

    /**
     * Opens a chat on another network through my own bridge for it (§10.5): [target] is `net/text`. Waits for the
     * bridge (up to 20 s on the server); its errors come back as [com.amolven.hcp.core.api.HcpException].
     */
    suspend fun openBridged(target: String): Entry? {
        val c = api.openBridged(target)
        val e = onStore { store.mergeConv(c) }
        if (e != null && onStore { e.messages.isEmpty() && e.info.lastN > 0 }) {
            val page = api.history(c.id, limit = 50)
            onStore { store.addHistory(c.id, page.messages, page.more) }
        }
        return e
    }

    suspend fun rename(conv: String, title: String) {
        val c = api.updateConversation(conv, title = title.trim())
        onStore { store.mergeConv(c) }
    }

    suspend fun setHistory(conv: String, history: String) {
        val c = api.updateConversation(conv, history = history)
        onStore { store.mergeConv(c) }
    }

    suspend fun addMember(conv: String, addr: String) {
        val c = api.addMember(conv, addr)
        onStore { store.mergeConv(c) }
    }

    /** Removes a member; removing ourselves is leaving (the server answers 204). */
    suspend fun removeMember(conv: String, addr: String) {
        val c = api.removeMember(conv, addr)
        onStore {
            if (c != null) store.mergeConv(c) else if (store.isMe(addr)) store.dropConv(conv, byMe = true)
        }
    }

    // ---------------------------------------------------------------- typing

    private val typingSent = HashMap<String, Long>()

    /** Called as the person types: says "typing" at most every 3 s (only over the WebSocket). */
    fun typing(conv: String) {
        val now = nowMillis()
        val last = typingSent[conv] ?: 0L
        if (now - last < 3_000) return
        typingSent[conv] = now
        sync.sendTyping(conv, true)
    }

    /** The person stopped typing, sent, or left the chat. */
    fun stoppedTyping(conv: String) {
        if (typingSent.remove(conv) != null) sync.sendTyping(conv, false)
    }
}
