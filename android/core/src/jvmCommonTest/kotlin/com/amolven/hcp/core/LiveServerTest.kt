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
 * With HCP_TEST_SERVER_2, the same server at another address (http://127.0.0.2:8090), also moving between the two.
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

    /**
     * §4.1: moving back and forth between two addresses while both people write, with every third answer lost on its
     * way back: nothing is missing, doubled or out of order.
     */
    @Test
    fun `moving between addresses loses and doubles nothing`() {
        val one = ServerAddress.parse(server ?: return) ?: error("bad HCP_TEST_SERVER")
        val two = ServerAddress.parse(System.getenv("HCP_TEST_SERVER_2")?.takeIf { it.isNotBlank() } ?: return) ?: error("bad HCP_TEST_SERVER_2")
        runBlocking { withTimeout(90_000) { moving(one, two) } }
    }

    private suspend fun moving(one: ServerAddress, two: ServerAddress) {
        val lost = java.util.concurrent.atomic.AtomicInteger()
        val sends = java.util.concurrent.atomic.AtomicInteger()
        val http = HttpClient(OkHttp) { configure() }
        val lossy = HttpClient(OkHttp) {
            engine {
                addInterceptor { chain ->
                    val r = chain.proceed(chain.request())
                    if (chain.request().method == "POST" && chain.request().url.encodedPath.endsWith("/messages") && sends.incrementAndGet() % 3 == 0) {
                        lost.incrementAndGet()
                        r.close()
                        throw java.io.IOException("the answer got lost")
                    }
                    r
                }
            }
            configure()
        }
        val disc = HcpApi.discover(http, one)
        val anon = HcpApi.anonymous(http, disc.api)
        val sfx = (1..6).map { ('a'..'z').random() }.joinToString("")
        anon.register("alice$sfx", "password123", "Alice")
        anon.register("bob$sfx", "password123", "Bob")
        val alice = anon.login("alice$sfx", "password123", "Test phone")
        val bob = HcpApi(http, disc.api, anon.login("bob$sfx", "password123", "Test laptop").token)
        val conv = bob.createConversation("direct", listOf("alice$sfx"))

        val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        val store = ChatStore()
        val api = HcpApi(lossy, disc.api, alice.token)
        val session = ChatSession(api, store, scope, storeThread, {})
        withContext(storeThread) { store.setIdentity(alice.user, alice.device.id, disc) }
        session.bootstrap()
        session.sync.start()
        waitFor("live") { session.sync.state.value == ConnState.Live }

        val ends = listOf(HcpApi.Endpoint(lossy, disc.api), HcpApi.Endpoint(lossy, two.origin + "/v1"))
        repeat(30) { i ->
            withContext(storeThread) { session.send(conv.id, "alice $i", txn = "a-$i") }
            bob.send(conv.id, buildSend("b-$i", "bob $i"))
            if (i % 4 == 0) {
                api.endpoint = ends[(i / 4 + 1) % 2]
                session.sync.reconnect()
            }
            delay(40)
        }
        waitFor("everything", 400) {
            withContext(storeThread) { store.entry(conv.id)!!.let { e -> e.pending.isEmpty() && e.messages.size >= 60 } }
        }
        delay(500) // anything doubled would come now
        assertTrue(lost.get() > 0)
        val want = (0 until 30).flatMap { listOf("alice $it", "bob $it") }.sorted()
        withContext(storeThread) {
            val got = store.entry(conv.id)!!.messages
            assertEquals(want, got.mapNotNull { it.body?.text }.sorted())
            assertEquals((1L..60L).toList(), got.map { it.n })
            assertEquals((0 until 30).map { "bob $it" }, got.mapNotNull { it.body?.text }.filter { it.startsWith("bob") })
        }
        scope.cancel()
    }

    /**
     * What a phone goes through in a day: away for hours while hundreds of messages come, writing meanwhile, a server
     * brought back from an older backup, a file there and back.
     */
    @Test
    fun `a phone that was away catches up`() {
        val address = ServerAddress.parse(server ?: return) ?: error("bad HCP_TEST_SERVER")
        runBlocking { withTimeout(120_000) { away(address) } }
    }

    private suspend fun away(address: ServerAddress) {
        val http = HttpClient(OkHttp) { configure() }
        val disc = HcpApi.discover(http, address)
        val anon = HcpApi.anonymous(http, disc.api)
        val sfx = (1..6).map { ('a'..'z').random() }.joinToString("")
        anon.register("ann$sfx", "password123", "Ann")
        anon.register("ben$sfx", "password123", "Ben")
        val ann = anon.login("ann$sfx", "password123", "Test phone")
        val ben = HcpApi(http, disc.api, anon.login("ben$sfx", "password123", "Test laptop").token)
        val conv = ben.createConversation("direct", listOf("ann$sfx"))

        val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        val store = ChatStore()
        val api = HcpApi(http, disc.api, ann.token)
        val session = ChatSession(api, store, scope, storeThread, {})
        withContext(storeThread) { store.setIdentity(ann.user, ann.device.id, disc) }
        session.bootstrap()
        session.sync.start()
        waitFor("live") { session.sync.state.value == ConnState.Live }

        // Out of reach: what she writes waits, what he writes piles up, past what one answer carries.
        api.endpoint = HcpApi.Endpoint(http, "http://127.0.0.1:1/v1")
        session.sync.reconnect()
        withContext(storeThread) { session.send(conv.id, "from the train", txn = "train") }
        repeat(450) { ben.send(conv.id, buildSend("p-$it", "while away $it")) }
        waitFor("offline") { session.sync.state.value != ConnState.Live }
        assertEquals(1, withContext(storeThread) { store.entry(conv.id)!!.pending.size })
        api.endpoint = HcpApi.Endpoint(http, disc.api)
        session.sync.reconnect()
        withContext(storeThread) { session.retry(conv.id, "train") }
        waitFor("everything", 400) { withContext(storeThread) { store.entry(conv.id)!!.let { e -> e.pending.isEmpty() && e.messages.size == 451 } } }
        withContext(storeThread) {
            val e = store.entry(conv.id)!!
            assertEquals((1L..451L).toList(), e.messages.map { it.n })
            assertEquals((0 until 450).map { "while away $it" }, e.messages.mapNotNull { it.body?.text }.filter { it.startsWith("while") })
        }

        // The server is back from an older backup: its events end before the phone's.
        session.sync.stop()
        withContext(storeThread) { store.applyEvents(emptyList(), store.lastSeq + 1_000_000) }
        session.sync.start()
        waitFor("live again") { session.sync.state.value == ConnState.Live && withContext(storeThread) { store.lastSeq < 1_000_000 } }
        ben.send(conv.id, buildSend("after", "after the restore"))
        waitFor("news after the restore") { withContext(storeThread) { store.entry(conv.id)!!.messages.any { it.body?.text == "after the restore" } } }

        // A file, larger than any buffer on the way.
        val bytes = ByteArray(3_000_000) { (it * 31).toByte() }
        val upload = object : com.amolven.hcp.core.api.Upload {
            override val name = "big.bin"
            override val size = bytes.size.toLong()
            override val mime = "application/octet-stream"
            override fun open(): kotlinx.io.RawSource = kotlinx.io.Buffer().apply { write(bytes) }
        }
        withContext(storeThread) { session.send(conv.id, "", upload = upload, txn = "file") }!!.join()
        waitFor("the file") { withContext(storeThread) { store.entry(conv.id)!!.messages.any { it.txn == "file" } } }
        val url = withContext(storeThread) { store.entry(conv.id)!!.messages.first { it.txn == "file" }.files.single().url!! }
        assertTrue(bytes.contentEquals(java.net.URI(url).toURL().readBytes()))
        scope.cancel()
    }

    private fun buildSend(txn: String, text: String) = kotlinx.serialization.json.buildJsonObject {
        put("txn", kotlinx.serialization.json.JsonPrimitive(txn))
        put("type", kotlinx.serialization.json.JsonPrimitive("msg.text"))
        put("body", kotlinx.serialization.json.buildJsonObject { put("text", kotlinx.serialization.json.JsonPrimitive(text)) })
    }

    private suspend fun waitFor(what: String, tries: Int = 150, check: suspend () -> Boolean) {
        repeat(tries) {
            if (check()) return
            delay(100)
        }
        error("timed out waiting for $what")
    }
}
