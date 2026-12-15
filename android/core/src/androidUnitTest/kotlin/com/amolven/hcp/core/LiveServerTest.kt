package com.amolven.hcp.core

import com.amolven.hcp.core.api.Hcp.configure
import com.amolven.hcp.core.api.HcpApi
import com.amolven.hcp.core.api.ServerAddress
import com.amolven.hcp.core.state.ChatStore
import com.amolven.hcp.core.state.ConnState
import com.amolven.hcp.core.sync.ChatSession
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
import kotlinx.coroutines.withTimeout
import java.util.concurrent.Executors
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/**
 * Against a running hcpd, when one is named (skipped otherwise):
 *
 *     HCP_TEST_SERVER=http://127.0.0.1:8090 ./gradlew :core:test
 *
 * Registers two fresh users and checks the real WebSocket path end to end: auth and sync frames, a message from
 * the other person, our own send matched by txn, typing, a disappearing message, and signing out on the server.
 */
class LiveServerTest {
    private val server = System.getenv("HCP_TEST_SERVER")?.takeIf { it.isNotBlank() }

    @Test
    fun `the WebSocket follows a real server`() {
        val address = ServerAddress.parse(server ?: return) ?: error("bad HCP_TEST_SERVER")
        runBlocking { withTimeout(60_000) { live(address) } }
    }

    private suspend fun live(address: ServerAddress) {
        val http = HttpClient(OkHttp) { configure() }
        val disc = HcpApi.discover(http, address)
        val anon = HcpApi.anonymous(http, disc.api)
        val sfx = (1..6).map { ('a'..'z').random() }.joinToString("")
        anon.register("ann$sfx", "password123", "Ann")
        anon.register("ben$sfx", "password123", "Ben")
        val ann = anon.login("ann$sfx", "password123", "Test phone")
        val ben = anon.login("ben$sfx", "password123", "Test laptop")
        val benApi = HcpApi(http, disc.api, ben.token)

        val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        var signedOut = false
        val store = ChatStore()
        val session = ChatSession(HcpApi(http, disc.api, ann.token) { signedOut = true }, store, scope, storeThread, { signedOut = true })
        withContext(storeThread) { store.setIdentity(ann.user, ann.device.id, disc) }
        session.bootstrap()
        session.sync.start()
        waitFor("live") { session.sync.state.value == ConnState.Live }

        val conv = benApi.createConversation("direct", listOf("ann$sfx"))
        benApi.send(conv.id, buildSend("b1", "hello from Ben"))
        waitFor("Ben's message") { withContext(storeThread) { store.entry(conv.id)?.messages?.any { it.body?.text == "hello from Ben" } == true } }
        assertEquals(1, withContext(storeThread) { store.entry(conv.id)!!.unread })

        withContext(storeThread) { session.send(conv.id, "hi Ben", txn = "ann-1") }!!.join()
        waitFor("our echo") { withContext(storeThread) { store.entry(conv.id)!!.let { e -> e.pending.isEmpty() && e.messages.any { it.txn == "ann-1" } } } }

        // Typing and disappearing messages come only over the WebSocket; send them from Ben's own socket.
        val benStore = ChatStore()
        val benSession = ChatSession(benApi, benStore, scope, storeThread, {})
        withContext(storeThread) { benStore.setIdentity(ben.user, ben.device.id, disc) }
        benSession.bootstrap()
        benSession.sync.start()
        waitFor("Ben live") { benSession.sync.state.value == ConnState.Live }
        benSession.sync.sendTyping(conv.id, true)
        waitFor("typing") { withContext(storeThread) { store.typingNames(store.entry(conv.id)!!) == listOf("Ben") } }
        withContext(storeThread) { benSession.send(conv.id, "this disappears", persist = false) }!!.join()
        waitFor("disappearing") { withContext(storeThread) { store.entry(conv.id)!!.ephemeral.any { it.body?.text == "this disappears" } } }
        assertEquals(2, withContext(storeThread) { store.entry(conv.id)!!.messages.size })

        // Signed out on the server: the socket closes, the reconnect's auth is refused, and the app hears so.
        HcpApi(http, disc.api, ann.token).logout()
        waitFor("signed out") { signedOut }
        assertTrue(signedOut)
        scope.cancel()
    }

    private fun buildSend(txn: String, text: String) = kotlinx.serialization.json.buildJsonObject {
        put("txn", kotlinx.serialization.json.JsonPrimitive(txn))
        put("type", kotlinx.serialization.json.JsonPrimitive("msg.text"))
        put("body", kotlinx.serialization.json.buildJsonObject { put("text", kotlinx.serialization.json.JsonPrimitive(text)) })
    }

    private suspend fun waitFor(what: String, check: suspend () -> Boolean) {
        repeat(150) {
            if (check()) return
            delay(100)
        }
        error("timed out waiting for $what")
    }
}
