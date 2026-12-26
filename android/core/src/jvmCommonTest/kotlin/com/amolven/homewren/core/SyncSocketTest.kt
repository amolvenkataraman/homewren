// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core

import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Hfcp.configure
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.sync.SyncEngine
import io.ktor.client.HttpClient
import io.ktor.client.engine.okhttp.OkHttp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** The sync engine against a WebSocket server that this test plays: what a connection must survive on a phone. */
class SyncSocketTest {
    private val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val sockets = CopyOnWriteArrayList<WebSocket>()
    @Volatile private var answersPings = true
    @Volatile private var takesSockets = true
    @Volatile private var takesPolls = true
    private val polls = CopyOnWriteArrayList<String>()

    private val server = MockWebServer().apply {
        dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().endsWith("/ws") && takesSockets -> MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
                    override fun onMessage(webSocket: WebSocket, text: String) {
                        when (Hfcp.json.parseToJsonElement(text).jsonObject["op"]!!.jsonPrimitive.content) {
                            "sync" -> {
                                sockets += webSocket
                                webSocket.send("""{"op":"events","next":7,"events":[]}""")
                            }
                            "ping" -> if (answersPings) webSocket.send("""{"op":"pong"}""")
                        }
                    }

                    override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {}
                })
                request.path.orEmpty().contains("/events?") -> {
                    val timeout = request.requestUrl!!.queryParameter("timeout")!!
                    polls += timeout
                    if (takesPolls) MockResponse().setBody("""{"next":7,"events":[]}""").setBodyDelay(if (timeout == "0") 0 else 30, TimeUnit.SECONDS)
                    else MockResponse().setResponseCode(502)
                }
                else -> MockResponse().setResponseCode(404).setBody("{}")
            }
        }
        start()
    }

    private val store = ChatStore()

    private fun engine(timing: SyncEngine.Timing) = SyncEngine(
        HfcpApi(HttpClient(OkHttp) { engine { config { proxy(java.net.Proxy.NO_PROXY) } }; configure() }, "http://127.0.0.1:${server.port}/v1", "tok"),
        store, scope, storeThread, {}, timing,
    )

    @AfterTest
    fun done() {
        scope.cancel()
        runCatching { server.shutdown() }
    }

    private suspend fun waitFor(what: String, check: () -> Boolean) {
        repeat(100) {
            if (check()) return
            delay(50)
        }
        error("timed out waiting for $what")
    }

    @Test
    fun `every frame about a call reaches the call, recording requests too`() = runBlocking<Unit> {
        val sync = engine(SyncEngine.Timing())
        val got = CopyOnWriteArrayList<String>()
        withContext(storeThread) { sync.callFrames = { got += it["op"]!!.jsonPrimitive.content } }
        sync.start()
        waitFor("live") { sync.state.value == ConnState.Live }
        val ops = listOf("call.offer", "call.roster", "call.speakers", "call.recording", "call.quality", "call.closed")
        for (op in ops) sockets.last().send("""{"op":"$op","call":"k_1","sid":"a"}""")
        sockets.last().send("""{"op":"something.new"}""")
        waitFor("the frames") { got.size >= ops.size }
        assertEquals(ops, got.toList())
    }

    @Test
    fun `a dead connection is noticed at once when the network changes`() = runBlocking<Unit> {
        // In the background: the next ping of its own would come in three minutes.
        val sync = engine(SyncEngine.Timing(pongTimeoutMs = 300))
        sync.setUiVisible(false)
        sync.start()
        waitFor("live") { sync.state.value == ConnState.Live }
        sync.check()
        delay(600)
        assertEquals(1, sockets.size, "a connection that answers stays")
        answersPings = false // the Wi-Fi it went over is gone; nothing says so
        sync.check()
        waitFor("a second connection") { sockets.size >= 2 }
    }

    @Test
    fun `without a server it is offline, not connected, and back within a moment of the server's return`() = runBlocking<Unit> {
        takesSockets = false
        takesPolls = false
        val sync = engine(SyncEngine.Timing(maxBackoffMs = 200))
        val states = CopyOnWriteArrayList<ConnState>()
        sync.start()
        repeat(60) { states += sync.state.value; delay(50) }
        assertTrue(ConnState.Polling !in states, "said it was connected: ${states.distinct()}")
        assertEquals(ConnState.Offline, sync.state.value)
        assertTrue(polls.all { it == "0" }, "only asks whether the server is there: $polls")
        takesPolls = true
        waitFor("connected by polling") { sync.state.value == ConnState.Polling }
    }
}
