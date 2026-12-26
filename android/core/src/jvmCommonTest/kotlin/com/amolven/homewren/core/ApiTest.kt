package com.amolven.homewren.core

import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Hfcp.configure
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.api.Upload
import com.amolven.homewren.core.state.Pending
import com.amolven.homewren.core.sync.ChatSession
import com.amolven.homewren.core.cache.Cache
import io.ktor.client.HttpClient
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.client.engine.mock.toByteArray
import io.ktor.client.request.HttpRequestData
import io.ktor.client.request.HttpResponseData
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.OutgoingContent
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.delay
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.io.Buffer
import java.util.concurrent.Executors
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertTrue

class ApiTest {
    private val r = Recorded.load()
    private val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
    private val json = headersOf(HttpHeaders.ContentType, "application/json")

    private fun client(handler: suspend MockRequestHandleScope.(HttpRequestData) -> HttpResponseData) =
        HttpClient(MockEngine { handler(it) }) { configure() }

    private fun bodyOf(req: HttpRequestData): String = when (val b = req.body) {
        is TextContent -> b.text
        else -> ""
    }

    private fun MockRequestHandleScope.error(status: HttpStatusCode, code: String) =
        respond("""{"error":{"code":"$code","message":"nope"}}""", status, json)

    @Test
    fun `discovery makes api absolute and refuses a downgrade`() = runBlocking<Unit> {
        val ok = client { respond("""{"hfcp":"0.1","api":"/v1","domain":null,"registration":"open","insecure":true,"extra":1}""", HttpStatusCode.OK, json) }
        val d = HfcpApi.discover(ok, ServerAddress.parse("chat.home.example")!!)
        assertEquals("https://chat.home.example/v1", d.api)
        assertTrue(d.insecure)
        assertTrue(d.registrationOpen)

        val down = client { respond("""{"hfcp":"0.1","api":"http://chat.home.example/v1"}""", HttpStatusCode.OK, json) }
        assertFailsWith<HfcpException> { HfcpApi.discover(down, ServerAddress.parse("chat.home.example")!!) }
        val notHfcp = client { respond("<html>", HttpStatusCode.OK) }
        assertFailsWith<HfcpException> { HfcpApi.discover(notHfcp, ServerAddress.parse("chat.home.example")!!) }
    }

    @Test
    fun `errors carry the server's code, and 401 reports the session over once per call`() = runBlocking<Unit> {
        var signedOut = 0
        val api = HfcpApi(client { error(HttpStatusCode.Unauthorized, "auth.required") }, "https://h/v1", "tok") { signedOut++ }
        val e = assertFailsWith<HfcpException> { api.me() }
        assertEquals("auth.required", e.code)
        assertTrue(e.signedOut)
        assertEquals(1, signedOut)
        // Signing in (no token yet) never counts as being signed out.
        val anon = HfcpApi(client { error(HttpStatusCode.Unauthorized, "auth.invalid") }, "https://h/v1", null) { signedOut++ }
        assertFailsWith<HfcpException> { anon.login("a", "b", "Phone") }
        assertEquals(1, signedOut)
    }

    @Test
    fun `a send that fails with a server error is retried with the same txn`() = runBlocking<Unit> {
        val txns = mutableListOf<String>()
        val echo = r.message("msg.new", 0) // Asha's "Bring bread", txn t-second, from this device
        val http = client { req ->
            if (req.url.encodedPath.endsWith("/messages")) {
                txns += Hfcp.json.parseToJsonElement(bodyOf(req)).jsonObject["txn"]!!.jsonPrimitive.content
                if (txns.size == 1) error(HttpStatusCode.ServiceUnavailable, "internal")
                else respond(Hfcp.json.encodeToString(Message.serializer(), echo), HttpStatusCode.Created, json)
            } else error(HttpStatusCode.NotFound, "not_found")
        }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HfcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
        val job = withContext(storeThread) { session.send(r.direct, "  Bring bread ", txn = "t-second") }!!
        job.join()
        assertEquals(listOf("t-second", "t-second"), txns)
        withContext(storeThread) {
            val e = store.entry(r.direct)!!
            assertTrue(e.pending.isEmpty())
            assertEquals("Bring bread", e.messages.last().body?.text)
        }
    }

    @Test
    fun `text sends on their way are kept in the outbox and resumed with the same txn`() = runBlocking<Unit> {
        // Before: a text on its way, one the server refused, a photo and a disappearing message.
        val (before, _) = withContext(storeThread) { recordedStore(r) }
        withContext(storeThread) {
            before.addPending(Pending(txn = "t-later", conv = r.direct, type = Message.TYPE_TEXT, text = "See you", replyTo = null, persist = true, sent = "2026-12-14T19:11:00Z"))
            before.addPending(Pending(txn = "t-sent", conv = r.direct, type = Message.TYPE_TEXT, text = "Bring bread", replyTo = null, persist = true, sent = "2026-12-14T19:10:56Z", status = Pending.Status.Retrying))
            before.addPending(Pending(txn = "t-refused", conv = r.direct, type = Message.TYPE_TEXT, text = "nope", replyTo = null, persist = true, sent = "2026-12-14T19:12:00Z", status = Pending.Status.Failed))
            before.addPending(Pending(txn = "t-eph", conv = r.direct, type = Message.TYPE_TEXT, text = "gone soon", replyTo = null, persist = false, sent = "2026-12-14T19:12:00Z"))
            before.addPending(Pending(txn = "t-photo", conv = r.direct, type = Message.TYPE_FILE, text = null, replyTo = null, persist = true, sent = "2026-12-14T19:12:00Z",
                upload = object : Upload { override val name = "a.jpg"; override val mime = "image/jpeg"; override val size = 3L; override fun open() = Buffer() }))
        }
        val kept = withContext(storeThread) { Cache.pendingTexts(before) }
        assertEquals(listOf("t-sent", "t-later", "t-refused"), kept.map { it.txn }, "texts only, oldest first; no files, no disappearing ones")
        assertEquals(listOf(false, false, true), kept.map { it.failed })
        val outbox = Cache.decodeOutbox(Cache.encodeOutbox(Cache.Outbox(deviceId = "d_1", sends = kept + Cache.PendingText("t-gone", "c_gone", "hi", sent = "2026-12-14T19:13:00Z"))))!!

        // After a restart: the same txns go out again; the refused one waits for Retry; a vanished conversation's is dropped.
        val txns = mutableListOf<String>()
        val echo = r.message("msg.new", 0) // "Bring bread", txn t-second
        val http = client { req ->
            if (req.url.encodedPath.endsWith("/messages")) {
                val txn = Hfcp.json.parseToJsonElement(bodyOf(req)).jsonObject["txn"]!!.jsonPrimitive.content
                synchronized(txns) { txns += txn }
                respond(Hfcp.json.encodeToString(Message.serializer(), echo.copy(id = "m_$txn", txn = txn)), HttpStatusCode.Created, json)
            } else error(HttpStatusCode.NotFound, "not_found")
        }
        val (after, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HfcpApi(http, "https://h/v1", "tok"), after, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
        val placed = withContext(storeThread) { session.resume(outbox.sends) }
        assertEquals(listOf("t-sent", "t-later", "t-refused"), placed.map { it.txn })
        withTimeout(5_000) {
            while (withContext(storeThread) { after.entry(r.direct)!!.pending.size } > 1) delay(20)
        }
        assertEquals(setOf("t-sent", "t-later"), synchronized(txns) { txns.toSet() })
        withContext(storeThread) {
            val left = after.entry(r.direct)!!.pending.single()
            assertEquals("t-refused", left.txn)
            assertEquals(Pending.Status.Failed, left.status)
        }
    }

    @Test
    fun `events resync - a cursor past the server's rebuilds from sync and follows from its seq`() = runBlocking<Unit> {
        val calls = mutableListOf<String>()
        val http = client { req ->
            val path = req.url.encodedPath
            synchronized(calls) { calls += path + (req.url.parameters["after"]?.let { "?after=$it" } ?: "") }
            when {
                path.endsWith("/events") && req.url.parameters["after"] == "999999" ->
                    respond("""{"error":{"code":"events.resync","message":"resync"}}""", HttpStatusCode.Conflict, json)
                path.endsWith("/events") -> respond("""{"next":${r.snapshot.seq},"events":[]}""", HttpStatusCode.OK, json)
                path.endsWith("/sync") -> respond(Hfcp.json.encodeToString(com.amolven.homewren.core.api.SyncSnapshot.serializer(), r.snapshot), HttpStatusCode.OK, json)
                else -> error(HttpStatusCode.NotFound, "not_found")
            }
        }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        withContext(storeThread) { store.applyEvents(emptyList(), next = 999_999) } // as before the server was restored
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        // No WebSocket in the mock engine: after two failed tries the engine long-polls.
        val timing = com.amolven.homewren.core.sync.SyncEngine.Timing(openTimeoutMs = 200, maxBackoffMs = 200, socketRetryWhilePollingMs = 60_000)
        val session = ChatSession(HfcpApi(http, "https://h/v1", "tok"), store, scope, storeThread, {}, timing)
        session.sync.start()
        try {
            withTimeout(10_000) {
                while (withContext(storeThread) { store.lastSeq } != r.snapshot.seq) delay(50)
            }
        } finally {
            session.sync.stop()
        }
        val seen = synchronized(calls) { calls.toList() }
        assertTrue("/v1/events?after=999999" in seen, "asked from the stale cursor: $seen")
        assertTrue(seen.indexOf("/v1/sync") > seen.indexOf("/v1/events?after=999999"), "then rebuilt from /sync: $seen")
        assertEquals(r.snapshot.seq, withContext(storeThread) { store.lastSeq })
    }

    @Test
    fun `the WebSocket pings every 25 s on screen and every 3 minutes in the background`() {
        val (store, _) = recordedStore(r)
        val session = ChatSession(HfcpApi(client { error(HttpStatusCode.NotFound, "not_found") }, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob()), storeThread, {})
        assertEquals(25_000L, session.sync.pingIntervalMs)
        session.sync.setUiVisible(false)
        assertEquals(180_000L, session.sync.pingIntervalMs)
        session.sync.setUiVisible(true)
        assertEquals(25_000L, session.sync.pingIntervalMs)
    }

    @Test
    fun `a send the server refuses is marked failed, with its words`() = runBlocking<Unit> {
        val http = client { error(HttpStatusCode.Forbidden, "forbidden") }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HfcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
        withContext(storeThread) { session.send(r.direct, "hi", txn = "t1") }!!.join()
        withContext(storeThread) {
            val p = store.entry(r.direct)!!.pending.single()
            assertEquals(Pending.Status.Failed, p.status)
            assertEquals("nope", p.error)
        }
    }

    @Test
    fun `a photo is uploaded first, then sent by its id`() = runBlocking<Unit> {
        var uploaded = byteArrayOf()
        var uploadType = ""
        var sent = ""
        val echo = r.message("msg.new", 0)
        val http = client { req ->
            when {
                req.url.encodedPath.endsWith("/media") -> {
                    uploaded = (req.body as OutgoingContent).toByteArray()
                    uploadType = req.body.contentType.toString()
                    respond("""{"id":"sha256:abc","mime":"image/jpeg","size":3,"w":1,"h":1}""", HttpStatusCode.Created, json)
                }
                else -> {
                    sent = bodyOf(req)
                    respond(Hfcp.json.encodeToString(Message.serializer(), echo.copy(txn = "t-photo")), HttpStatusCode.Created, json)
                }
            }
        }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HfcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
        val photo = object : Upload {
            override val name = "IMG_1.jpg"
            override val mime = "image/jpeg"
            override val size = 3L
            override fun open() = Buffer().apply { write(byteArrayOf(1, 2, 3)) }
        }
        withContext(storeThread) { session.send(r.direct, "", upload = photo, txn = "t-photo") }!!.join()
        assertEquals(listOf<Byte>(1, 2, 3), uploaded.toList())
        assertEquals("image/jpeg", uploadType)
        val payload = Hfcp.json.parseToJsonElement(sent).jsonObject
        assertEquals("msg.file", payload["type"]!!.jsonPrimitive.content)
        assertEquals("sha256:abc", payload["files"]!!.jsonArray.single().jsonObject["id"]!!.jsonPrimitive.content)
        assertEquals("IMG_1.jpg", payload["files"]!!.jsonArray.single().jsonObject["name"]!!.jsonPrimitive.content)
        assertTrue("body" !in payload)
    }

    @Test
    fun `read markers only move forward and are posted once`() = runBlocking<Unit> {
        val posted = mutableListOf<String>()
        val http = client { req -> posted += bodyOf(req); respond("", HttpStatusCode.NoContent) }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HfcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
        session.markRead(r.direct, 1) // already read: our own message
        withContext(storeThread) { store.applyEvents(r.eventsUntil("reaction.added")) }
        session.markRead(r.direct, 3)
        session.markRead(r.direct, 2)
        assertEquals(listOf("""{"n":3}"""), posted)
        withContext(storeThread) { assertEquals(0, store.entry(r.direct)!!.unread) }
    }

    @Test
    fun `leaving drops the conversation`() = runBlocking<Unit> {
        val http = client { respond("", HttpStatusCode.NoContent) }
        val (store, rec) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HfcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
        session.removeMember(r.direct, r.asha)
        withContext(storeThread) {
            assertEquals(null, store.entry(r.direct))
            assertTrue(rec.log.any { it.startsWith("dropped Bob byMe=true") })
        }
    }

    @Test
    fun `addresses go in paths as one segment, and net slash text opens through the bridge`() = runBlocking<Unit> {
        val seen = mutableListOf<String>()
        val bodies = mutableListOf<String>()
        val http = client { req ->
            seen += req.method.value + " " + req.url.encodedPath
            bodies += bodyOf(req)
            when {
                req.url.encodedPath.endsWith("/conversations") -> respond("""{"id":"c_p","type":"direct","bridges":[{"id":"b_1","net":"matrix"}]}""", HttpStatusCode.OK, json)
                req.url.encodedPath.endsWith("/me/bridges") -> respond("""[{"id":"b_1","net":"matrix","name":"Matrix","user":"*matrix/alice","federated":true}]""", HttpStatusCode.OK, json)
                else -> respond("", HttpStatusCode.NoContent)
            }
        }
        val api = HfcpApi(http, "https://h/v1", "tok")
        api.removeMember("c_1", "matrix/bob:matrix.org")
        api.removeMember("c_1", "*discord/alice")
        api.react("m_1", "👍", add = true)
        val c = api.openBridged("matrix/bob:matrix.org")
        assertEquals("c_p", c.id)
        assertEquals("matrix", api.myBridges().single().net)
        assertEquals(
            listOf(
                "DELETE /v1/conversations/c_1/members/matrix%2Fbob%3Amatrix.org",
                "DELETE /v1/conversations/c_1/members/%2Adiscord%2Falice",
                "PUT /v1/messages/m_1/reactions/%F0%9F%91%8D",
                "POST /v1/conversations",
                "GET /v1/me/bridges",
            ),
            seen,
        )
        assertEquals("""{"target":"matrix/bob:matrix.org"}""", bodies[3])
    }

    @Test
    fun `a bridge's error comes back with its code`() = runBlocking<Unit> {
        val http = client { error(HttpStatusCode.NotFound, "bridge.not_found") }
        val e = assertFailsWith<HfcpException> { HfcpApi(http, "https://h/v1", "tok").openBridged("discord/123") }
        assertEquals("bridge.not_found", e.code)
        assertEquals(404, e.status)
    }
}
