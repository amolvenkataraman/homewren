package com.amolven.hcp.core.sync

import com.amolven.hcp.core.text.nowMillis
import kotlin.concurrent.Volatile
import com.amolven.hcp.core.api.Event
import com.amolven.hcp.core.api.Hcp
import com.amolven.hcp.core.api.HcpApi
import com.amolven.hcp.core.api.HcpException
import com.amolven.hcp.core.state.ChatStore
import com.amolven.hcp.core.state.ConnState
import io.ktor.client.plugins.timeout
import io.ktor.client.plugins.websocket.DefaultClientWebSocketSession
import io.ktor.client.plugins.websocket.webSocketSession
import io.ktor.websocket.CloseReason
import io.ktor.websocket.Frame
import io.ktor.websocket.close
import io.ktor.websocket.readText
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import kotlin.coroutines.CoroutineContext
import kotlin.random.Random

/**
 * Follows the event stream (§8; web: sync.ts).
 *
 * Preferred: one WebSocket to `<api>/ws`. First frame `{"op":"auth"}`, then `{"op":"sync","after":lastSeq}`; the
 * server sends everything after that and then pushes new events. A ping every 25 s while someone looks at the app
 * (or is in a call), every 3 minutes when only the background service holds the socket (each ping wakes the phone's
 * radio); a missing pong means a dead socket. Coming back to the front pings at once. On close: reconnect with backoff (1 s doubling to 30 s), resyncing from lastSeq. [kick] reconnects at once
 * (the network came back).
 *
 * Fallback: when the WebSocket fails to come up twice in a row, long-poll `/events` (after=lastSeq, timeout=30) and
 * keep trying the WebSocket every minute. Long-poll clients get no typing or disappearing messages.
 *
 * Both paths feed [ChatStore.applyEvents], which skips anything at or below lastSeq, so overlap is harmless.
 *
 * `events.resync` (§8, §9): our lastSeq is past the server's latest event (it was restored from an older backup), so
 * nothing would ever come. Both paths then rebuild from `GET /sync` ([ChatStore.bootstrap], which keeps sends on their
 * way) and follow from its seq. Every
 * store call runs in [storeContext] (the store is single-threaded).
 */
class SyncEngine(
    private val api: HcpApi,
    private val store: ChatStore,
    private val scope: CoroutineScope,
    private val storeContext: CoroutineContext,
    private val onAuthError: (HcpException) -> Unit,
    private val timing: Timing = Timing(),
) {
    data class Timing(
        val pingMs: Long = 25_000,
        /** With nobody looking ([setUiVisible] false): the radio wakes for this connection only this often. */
        val backgroundPingMs: Long = 180_000,
        val pongTimeoutMs: Long = 10_000,
        val openTimeoutMs: Long = 10_000,
        val maxBackoffMs: Long = 30_000,
        val socketRetryWhilePollingMs: Long = 60_000,
    )

    private val _state = MutableStateFlow(ConnState.Offline)
    val state: StateFlow<ConnState> = _state

    @Volatile private var loop: Job? = null
    @Volatile private var poller: Job? = null
    @Volatile private var socket: DefaultClientWebSocketSession? = null
    @Volatile private var live = false
    @Volatile private var authFailed = false
    private val kicks = Channel<Unit>(Channel.CONFLATED)
    private val pingNow = Channel<Unit>(Channel.CONFLATED)

    /** Whether someone is looking at the app (or in a call): the fast ping. False: the background one. */
    @Volatile var uiVisible: Boolean = true
        private set

    /** The app came to the front (ping now, then every 25 s) or went to the background (every 3 minutes). */
    fun setUiVisible(visible: Boolean) {
        if (uiVisible == visible) return
        uiVisible = visible
        if (visible) pingNow.trySend(Unit)
    }

    /** The ping interval right now. */
    val pingIntervalMs: Long get() = if (uiVisible) timing.pingMs else timing.backgroundPingMs

    val running: Boolean get() = loop?.isActive == true

    fun start() {
        if (running) return
        authFailed = false
        loop = scope.launch { run() }
    }

    fun stop() {
        loop?.cancel()
        loop = null
        stopPolling()
        socket = null
        live = false
        _state.value = ConnState.Offline
    }

    /** Reconnect now instead of waiting out the backoff (the network changed, the app came to the front). */
    fun kick() {
        if (!live) kicks.trySend(Unit)
    }

    @Volatile private var attempt: Job? = null
    @Volatile private var moved = false

    /**
     * The app moved to another of the server's addresses ([HcpApi.endpoint], §4.1): drop the connection, live or
     * not, and connect there at once, from the same lastSeq.
     */
    fun reconnect() {
        if (!running) return
        moved = true
        attempt?.cancel()
        kicks.trySend(Unit)
    }

    /**
     * Calls (§6.9, Calls profile v2): media is negotiated on this socket. [callFrames] gets every `call.*` frame and
     * every `error` frame about a call; [onLive] runs whenever the socket becomes live again, so a call's media
     * session can re-attach. Both run in the store's context.
     */
    @Volatile var callFrames: ((JsonObject) -> Unit)? = null
    @Volatile var onLive: (() -> Unit)? = null

    /** Sends a `call.*` op. False when the WebSocket isn't live (calls need it; long-polling can't carry them). */
    fun sendCall(op: JsonObject): Boolean {
        val s = socket ?: return false
        if (!live) return false
        return s.outgoing.trySend(Frame.Text(op.toString())).isSuccess
    }

    /**
     * Presence (§6.12): whether the phone is in use (in front, screen on, touched within ten minutes). Sent with
     * `platform: mobile` once on every (re)connect, then only when it changes; the background connection stays and
     * just says `active: false`.
     */
    @Volatile var presenceActive: Boolean = false
        private set

    fun setPresenceActive(active: Boolean) {
        if (presenceActive == active) return
        presenceActive = active
        sendPresence()
    }

    private fun sendPresence(): Boolean {
        val s = socket ?: return false
        if (!live) return false
        val op = buildJsonObject { put("op", "presence"); put("active", presenceActive); put("platform", PLATFORM) }
        return s.outgoing.trySend(Frame.Text(op.toString())).isSuccess
    }

    /** Sends a typing indicator; only possible over a live WebSocket. */
    fun sendTyping(conv: String, on: Boolean) {
        val s = socket ?: return
        if (!live) return
        s.outgoing.trySend(Frame.Text(buildJsonObject { put("op", "typing"); put("conv", conv); put("on", on) }.toString()))
    }

    private suspend fun run() {
        var fails = 0
        var backoff = 1_000L
        while (currentCoroutineContext().isActive) {
            if (poller == null) _state.value = ConnState.Connecting
            moved = false
            val wasLive = try {
                // In a job of its own, so that [reconnect] can end it whatever it is waiting for.
                coroutineScope { async { connectOnce() }.also { attempt = it }.await() }
            } catch (e: CancellationException) {
                if (!currentCoroutineContext().isActive) throw e
                false // the socket's own scope was cancelled (closed under us): just a failed connection
            } catch (e: Exception) {
                false
            }
            socket = null
            live = false
            if (authFailed) {
                _state.value = ConnState.Offline
                return
            }
            if (moved) {
                fails = 0
                kicks.trySend(Unit)
            } else if (wasLive) {
                fails = 0
                backoff = 1_000L
            } else {
                fails++
            }
            if (fails >= 2 && poller == null) startPolling()
            if (poller == null) _state.value = ConnState.Connecting
            val wait = if (poller != null) timing.socketRetryWhilePollingMs else backoff
            backoff = minOf(backoff * 2, timing.maxBackoffMs)
            val kicked = withTimeoutOrNull(wait + Random.nextLong(500)) { kicks.receive() } != null
            if (kicked) backoff = 1_000L
        }
    }

    /** One WebSocket connection, until it closes. True if it ever became live (first events frame received). */
    private suspend fun connectOnce(): Boolean {
        val at = api.endpoint
        val ws = at.http.webSocketSession(com.amolven.hcp.core.api.ServerAddress.webSocketUrl(at.base)) {
            timeout { requestTimeoutMillis = Long.MAX_VALUE }
        }
        var becameLive = false
        try {
            coroutineScope {
                val token = api.token.orEmpty()
                ws.send(Frame.Text(buildJsonObject { put("op", "auth"); put("token", token) }.toString()))
                val after = withContext(storeContext) { store.lastSeq }
                ws.send(Frame.Text(buildJsonObject { put("op", "sync"); put("after", after) }.toString()))
                socket = ws
                var lastPong = nowMillis()
                val opener = launch {
                    delay(timing.openTimeoutMs)
                    if (!live) ws.close(CloseReason(CloseReason.Codes.NORMAL, "no answer"))
                }
                val pinger = launch {
                    while (isActive) {
                        withTimeoutOrNull(pingIntervalMs) { pingNow.receive() }
                        val sentAt = nowMillis()
                        ws.send(Frame.Text("""{"op":"ping"}"""))
                        delay(timing.pongTimeoutMs)
                        if (lastPong < sentAt) {
                            ws.close(CloseReason(CloseReason.Codes.GOING_AWAY, "no pong"))
                            break
                        }
                    }
                }
                try {
                    for (frame in ws.incoming) {
                        if (frame !is Frame.Text) continue
                        val obj = runCatching { Hcp.json.parseToJsonElement(frame.readText()).jsonObject }.getOrNull() ?: continue
                        when (obj["op"]?.jsonPrimitive?.content) {
                            "events" -> {
                                val events = obj["events"]?.let { Hcp.json.decodeFromJsonElement(ListSerializer(Event.serializer()), it) }.orEmpty()
                                val next = obj["next"]?.jsonPrimitive?.longOrNull
                                withContext(storeContext) { store.applyEvents(events, next, obj["now"]?.jsonPrimitive?.content) }
                                if (!live) {
                                    live = true
                                    becameLive = true
                                    opener.cancel()
                                    stopPolling()
                                    _state.value = ConnState.Live
                                    sendPresence()
                                    onLive?.let { f -> withContext(storeContext) { f() } }
                                }
                            }
                            "ephemeral" -> (obj["event"] as? JsonObject)?.let { ev ->
                                val event = runCatching { Hcp.json.decodeFromJsonElement(Event.serializer(), ev) }.getOrNull()
                                if (event != null) withContext(storeContext) { store.applyEphemeral(event) }
                            }
                            "pong" -> lastPong = nowMillis()
                            "call.offer", "call.roster", "call.speakers", "call.closed" ->
                                callFrames?.let { f -> withContext(storeContext) { f(obj) } }
                            "error" -> {
                                val errCode = (obj["error"] as? JsonObject)?.get("code")?.jsonPrimitive?.content
                                if (errCode == RESYNC) {
                                    // The server pushes nothing more until the next sync: rebuild, then sync from there.
                                    resync()
                                    val from = withContext(storeContext) { store.lastSeq }
                                    ws.send(Frame.Text(buildJsonObject { put("op", "sync"); put("after", from) }.toString()))
                                    continue
                                }
                                if (obj["call"] != null) {
                                    callFrames?.let { f -> withContext(storeContext) { f(obj) } }
                                    continue
                                }
                                val err = obj["error"] as? JsonObject
                                val code = err?.get("code")?.jsonPrimitive?.content.orEmpty()
                                if (code.startsWith("auth.")) {
                                    authFailed = true
                                    val message = err?.get("message")?.jsonPrimitive?.content ?: "Signed out"
                                    withContext(storeContext) { onAuthError(HcpException(401, code, message)) }
                                    ws.close(CloseReason(CloseReason.Codes.NORMAL, "signed out"))
                                }
                            }
                        }
                    }
                } finally {
                    opener.cancel()
                    pinger.cancel()
                }
            }
        } finally {
            socket = null
            runCatching { ws.close(CloseReason(CloseReason.Codes.NORMAL, "bye")) }
        }
        return becameLive
    }

    private fun startPolling() {
        if (poller != null) return
        _state.value = ConnState.Polling
        poller = scope.launch {
            var wait = 1_000L
            while (isActive) {
                try {
                    val after = withContext(storeContext) { store.lastSeq }
                    val page = api.events(after, 30)
                    withContext(storeContext) { store.applyEvents(page.events, page.next, page.now) }
                    // No ephemeral events over long-polling: refresh presence with each page instead.
                    if (!live) {
                        try {
                            val p = api.presence()
                            withContext(storeContext) { store.applyPresenceSnapshot(p) }
                        } catch (e: CancellationException) {
                            throw e
                        } catch (e: Exception) {
                            // An older server without presence: show none.
                        }
                    }
                    if (!live) _state.value = ConnState.Polling
                    wait = 1_000L
                } catch (e: CancellationException) {
                    throw e
                } catch (e: HcpException) {
                    if (e.signedOut) break // HcpApi already reported it
                    if (e.code == RESYNC) {
                        try {
                            resync()
                            continue
                        } catch (e: CancellationException) {
                            throw e
                        } catch (_: Exception) {
                            // Offline again: back off below, and the next page asks again.
                        }
                    }
                    if (!live) _state.value = ConnState.Offline
                    delay(wait)
                    wait = minOf(wait * 2, timing.maxBackoffMs)
                } catch (e: Exception) {
                    if (!live) _state.value = ConnState.Offline
                    delay(wait)
                    wait = minOf(wait * 2, timing.maxBackoffMs)
                }
            }
        }
    }

    /** Rebuilds the store from `GET /sync` after `events.resync`; its seq is where to follow from. */
    private suspend fun resync() {
        val snapshot = api.sync(50)
        withContext(storeContext) { store.bootstrap(snapshot) }
    }

    private companion object {
        const val PLATFORM = "mobile"
        const val RESYNC = "events.resync"
    }

    private fun stopPolling() {
        poller?.cancel()
        poller = null
    }
}
