package com.amolven.homewren.core.sync

import com.amolven.homewren.core.api.Interaction
import com.amolven.homewren.core.api.BotCommand
import com.amolven.homewren.core.Lock
import com.amolven.homewren.core.text.now
import com.amolven.homewren.core.text.nowMillis
import kotlin.concurrent.Volatile
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.ReactionChange
import com.amolven.homewren.core.api.Upload
import com.amolven.homewren.core.api.isNetwork
import com.amolven.homewren.core.api.isRetryable
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.Entry
import com.amolven.homewren.core.state.Pending
import com.amolven.homewren.core.state.StoreEffects
import com.amolven.homewren.core.text.Texts
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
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
    val api: HfcpApi,
    val store: ChatStore,
    val scope: CoroutineScope,
    private val storeContext: CoroutineContext,
    onAuthError: (HfcpException) -> Unit,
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
        loadLater()
        loadChildren(new = false)
    }

    /**
     * Fetches the server's third-party list (§5.4) into [refused], which enforces it with the built-in one as a
     * union. The app calls this after sign-in and on every reconnect; the list is also kept in the cache.
     */
    suspend fun refreshBlockedHosts(refused: com.amolven.homewren.core.net.ThirdPartyList = com.amolven.homewren.core.net.ThirdPartyList.app) {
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
    suspend fun setStatus(status: com.amolven.homewren.core.state.OwnStatus, until: kotlinx.datetime.Instant?) {
        val me = api.setStatus(status.wire, if (status == com.amolven.homewren.core.state.OwnStatus.Auto) null else until?.toString())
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
            } catch (e: HfcpException) {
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

    @Volatile private var laterLoad: Job? = null

    /** What my server sends later (§7.1); an older server without it leaves the list empty. */
    override fun loadLater() {
        laterLoad?.cancel()
        laterLoad = scope.launch {
            delay(200)
            runCatching { api.later() }.onSuccess { list -> onStore { store.setLater(list) } }
        }
    }

    @Volatile private var childrenLoad: Job? = null

    // How often someone new was announced, and up to which one the person has been told: a load that is replaced or
    // fails before it got the list must not swallow the news.
    @Volatile private var announced = 0
    @Volatile private var told = 0

    /**
     * What I see of children's accounts (§6.13): the ones I look after and what waits for me, or my own rules when
     * this is one. The server says whether it is quiet, so it is asked again when that ends, and once a minute for
     * when it starts. An older server without them leaves everything empty.
     */
    override fun loadChildren(new: Boolean) {
        if (new) announced++
        childrenLoad?.cancel()
        childrenLoad = scope.launch {
            delay(200)
            while (true) {
                val upTo = announced
                val next = try {
                    refreshChildren(new = upTo > told).also { told = maxOf(told, upTo) }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: HfcpException) {
                    if (!e.isRetryable) return@launch
                    null
                } catch (_: Exception) {
                    null
                }
                val (children, mine) = onStore { store.children to store.myChild }
                if (children.isEmpty() && mine == null && announced == told) return@launch
                delay(if (next == null) MINUTE else (next - nowMillis() + 500).coerceIn(1_000, MINUTE))
            }
        }
    }

    /** Reads them once, now (after changing something); returns when quiet hours change next, if they are on or lifted. */
    suspend fun refreshChildren(new: Boolean = false): Long? {
        val children = api.children()
        val approvals = api.approvals()
        // A child looks after nobody, and only a child has rules.
        val mine = if (children.isNotEmpty()) null else try {
            api.myChild()
        } catch (e: HfcpException) {
            if (e.status != 404) throw e
            null
        }
        onStore { store.setChildren(children, approvals, mine, new) }
        return com.amolven.homewren.core.api.Children.nextChange(children + listOfNotNull(mine))
    }

    /** Runs a change to a child's account and reads them again. */
    suspend fun changeChildren(change: suspend HfcpApi.() -> Unit) {
        api.change()
        loadChildren(new = false)
        afterwards { refreshChildren() }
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
            } catch (e: HfcpException) {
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
        uploads: List<Upload> = emptyList(),
        previewUris: List<Pair<String, Boolean>> = emptyList(),
        voicemail: com.amolven.homewren.core.api.Voicemail? = null,
        txn: String = Texts.newTxn(),
    ): Job? {
        val trimmed = text.trim()
        val allUploads = uploads.ifEmpty { listOfNotNull(upload) }
        if (trimmed.isEmpty() && allUploads.isEmpty()) return null
        if (store.entry(conv) == null) return null
        val previews = previewUris.ifEmpty { previewUri?.let { listOf(it to previewIsImage) } ?: emptyList() }
        val p = Pending(
            txn = txn, conv = conv, type = if (allUploads.isNotEmpty()) Message.TYPE_FILE else Message.TYPE_TEXT,
            text = trimmed.ifEmpty { null }, replyTo = replyTo, persist = persist, sent = now().toString(),
            upload = allUploads.singleOrNull(), uploads = allUploads,
            previewUri = previews.firstOrNull()?.first, previewIsImage = previews.firstOrNull()?.second == true,
            previewUris = previews, voicemail = voicemail,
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
    fun resume(sends: List<com.amolven.homewren.core.cache.Cache.PendingText>): List<com.amolven.homewren.core.cache.Cache.PendingText> {
        val placed = ArrayList<com.amolven.homewren.core.cache.Cache.PendingText>()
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
                        val allUploads = p.allUploads
                        val refs = p.allFileRefs.toMutableList()
                        if (allUploads.isNotEmpty() && refs.size < allUploads.size) {
                            val limit = onStore { store.discovery?.limits?.uploadBytes }
                            for (idx in refs.size until allUploads.size) {
                                val u = allUploads[idx]
                                if (limit != null && u.size > limit) {
                                    throw HfcpException(413, "limit.upload_size", "That file is too big (the limit is ${limit / 1024 / 1024} MB).")
                                }
                                val stored = api.upload(u)
                                refs += FileRef(id = stored.id, name = u.name)
                                val snapshot = refs.toList()
                                onStore { store.updatePending(conv, txn) { it.copy(fileRef = snapshot.firstOrNull(), fileRefs = snapshot) } }
                            }
                        }
                        val payload = buildJsonObject {
                            put("txn", txn)
                            put("type", p.type)
                            put("sent", p.sent)
                            p.text?.let { put("body", Hfcp.json.encodeToJsonElement(com.amolven.homewren.core.api.Body.serializer(), body(conv, it))) }
                            p.replyTo?.let { put("reply_to", it) }
                            if (refs.isNotEmpty()) put("files", JsonArray(refs.map { ref ->
                                buildJsonObject {
                                    put("id", ref.id)
                                    ref.name?.let { put("name", it) }
                                }
                            }))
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
                        if (e is HfcpException && e.signedOut) return@launch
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
        val r = api.edit(m.id, body(m.conv, text.trim()))
        onStore { store.upsertMessage(r.copy(conv = r.conv.ifBlank { m.conv })) }
    }

    suspend fun delete(m: Message) {
        val r = api.delete(m.id)
        onStore { store.upsertMessage(r.copy(conv = r.conv.ifBlank { m.conv })) }
    }

    // ---------------------------------------------------------------- cards, pins, send later

    /** Runs [block] to its end, also when the screen that asked for it is left. Started in the order they are asked for, up to their first wait. */
    fun finish(block: suspend () -> Unit): Job = scope.launch(start = kotlinx.coroutines.CoroutineStart.UNDISPATCHED) { block() }

    /** What someone typed, with its links and the people here it mentions. */
    private suspend fun body(conv: String, text: String) = Texts.makeBody(text, if ('@' in text) onStore { store.mentionable(conv) } else emptyList())

    // ---------------------------------------------------------------- bots (§11.5–11.7)

    private class KnownCommands(val at: Long, val bots: List<String>, val list: List<BotCommand>)

    private val commands = HashMap<String, KnownCommands>()

    /** The commands of the bots in [conv]; asked again after a minute, or when the bots change. */
    suspend fun commands(conv: String): List<BotCommand> {
        val bots = onStore { store.entry(conv)?.info?.members.orEmpty().filter { it.kind == "bot" }.map { it.addr } }
        if (bots.isEmpty()) return emptyList()
        val at = now().toEpochMilliseconds()
        onStore { commands[conv]?.takeIf { it.bots == bots && at - it.at < 60_000 } }?.let { return it.list }
        return api.commands(conv).also { onStore { commands[conv] = KnownCommands(at, bots, it) } }
    }

    /** Runs a bot's command. The caller keeps the [txn], so trying again never runs it twice. */
    suspend fun runCommand(conv: String, txn: String, c: BotCommand, options: JsonObject) =
        interact(Interaction(txn, conv, c.bot)) { api.runCommand(conv, txn, c, options) }

    suspend fun pressButton(m: Message, action: String) =
        interact(Interaction(Texts.newTxn(), m.conv, m.from.addr, message = m.id, action = action)) { api.pressButton(m.id, action) }

    private suspend fun interact(i: Interaction, post: suspend () -> String) {
        onStore { store.addInteraction(i) }
        val id = try {
            post()
        } catch (e: Throwable) {
            kotlinx.coroutines.withContext(kotlinx.coroutines.NonCancellable) { onStore { store.dropInteraction(i.key) } }
            throw e
        }
        onStore { store.interactionStarted(i.key, id) }
        scope.launch {
            delay(SILENT_AFTER_MS)
            onStore { store.interactionSilent(i.key) }
            delay(FORGET_AFTER_MS)
            onStore { store.dropInteraction(i.key) }
        }
    }

    private suspend fun landed(m: Message, conv: String) = onStore { store.upsertMessage(m.copy(conv = m.conv.ifBlank { conv })) }

    /** Sends a poll (§6.5). The caller keeps the [txn], so trying again never asks twice. */
    suspend fun sendPoll(conv: String, txn: String, question: String, options: List<String>, multiple: Boolean) =
        sendCard(conv, txn, Message.TYPE_POLL, "poll", buildJsonObject {
            put("question", question.trim())
            put("options", JsonArray(options.map(::JsonPrimitive)))
            put("multiple", multiple)
        })

    suspend fun sendList(conv: String, txn: String, title: String, items: List<String>) =
        sendCard(conv, txn, Message.TYPE_LIST, "list", buildJsonObject {
            put("title", title.trim())
            put("items", JsonArray(items.map(::JsonPrimitive)))
        })

    private suspend fun sendCard(conv: String, txn: String, type: String, field: String, card: JsonObject) =
        landed(api.send(conv, buildJsonObject { put("txn", txn); put("type", type); put("sent", now().toString()); put(field, card) }), conv)

    /** My whole choice in a poll; none takes it back. */
    suspend fun vote(m: Message, options: List<Int>) =
        landed(api.changeCard(m.id, "vote", buildJsonObject { put("options", JsonArray(options.map(::JsonPrimitive))) }), m.conv)

    /** Nobody votes after this. */
    suspend fun closePoll(m: Message) = landed(api.changeCard(m.id, "close", buildJsonObject {}), m.conv)

    /** Adds a list item under an [item] id of mine, or changes it. Each change names one item, so people don't undo each other. */
    suspend fun putItem(m: Message, item: String, change: com.amolven.homewren.core.api.ItemChange) = landed(api.changeCard(m.id, "items", buildJsonObject {
        put("item", item)
        change.text?.let { put("text", it) }
        change.done?.let { put("done", it) }
    }), m.conv)

    /** Removes items; [ticked]: only the ones still ticked. */
    suspend fun removeItems(m: Message, items: List<String>, ticked: Boolean = false) = landed(api.changeCard(m.id, "items/remove", buildJsonObject {
        put("items", JsonArray(items.map(::JsonPrimitive)))
        if (ticked) put("done", true)
    }), m.conv)

    /** Pins for everyone in the chat; the new list arrives as `conv.updated`. */
    suspend fun pin(message: String, on: Boolean) = api.pin(message, on)

    suspend fun loadPins(conv: String) {
        val list = api.pins(conv)
        onStore { store.setPinned(conv, list) }
    }

    /** Leaves a message with my server to send at [at] (§7.1); an [upload] goes first. Trying again with the same [txn] is the same message. */
    suspend fun sendLater(conv: String, txn: String, at: kotlinx.datetime.Instant, text: String, replyTo: String? = null, upload: Upload? = null) {
        // Trying again sends the same file: another copy would make it another message.
        val file = upload?.let { u -> laterFile?.takeIf { it.first === u }?.second ?: api.upload(u).also { laterFile = u to it } }
        api.sendLater(conv, buildJsonObject {
            put("txn", txn)
            put("at", at.toString())
            put("type", if (file != null) Message.TYPE_FILE else Message.TYPE_TEXT)
            text.trim().takeIf { it.isNotEmpty() }?.let { put("body", Hfcp.json.encodeToJsonElement(com.amolven.homewren.core.api.Body.serializer(), body(conv, it))) }
            replyTo?.let { put("reply_to", it) }
            if (file != null) put("files", JsonArray(listOf(buildJsonObject { put("id", file.id); upload.name?.let { put("name", it) } })))
        })
        laterFile = null
        afterwards { refreshLater() }
    }

    @Volatile private var laterFile: Pair<Upload, FileRef>? = null

    /** Another time and, when [text] isn't null, other words. */
    suspend fun changeLater(id: String, at: kotlinx.datetime.Instant, text: String? = null) {
        val conv = onStore { store.later.firstOrNull { it.id == id }?.conv }.orEmpty()
        api.changeLater(id, at.toString(), text?.let { body(conv, it.trim()) })
        afterwards { refreshLater() }
    }

    suspend fun cancelLater(id: String) {
        api.cancelLater(id)
        afterwards { refreshLater() }
    }

    /** Reads something again after a change the server took: that this fails doesn't mean the change did. */
    private suspend fun afterwards(read: suspend () -> Unit) {
        try {
            read()
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // The server's event, or the next connection, brings it.
        }
    }

    private suspend fun refreshLater() {
        val list = api.later()
        onStore { store.setLater(list) }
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
     * bridge (up to 20 s on the server); its errors come back as [com.amolven.homewren.core.api.HfcpException].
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

    private companion object {
        const val MINUTE = 60_000L

        /** After this long without a word, the bot didn't respond; it may still answer until the second (§11.7). */
        const val SILENT_AFTER_MS = 10_000L
        const val FORGET_AFTER_MS = 15 * 60_000L
    }
}
