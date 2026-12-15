package com.amolven.hcp.core

import com.amolven.hcp.core.api.Hcp
import com.amolven.hcp.core.api.Hcp.configure
import com.amolven.hcp.core.api.HcpApi
import com.amolven.hcp.core.api.HcpException
import com.amolven.hcp.core.api.Message
import com.amolven.hcp.core.api.ServerAddress
import com.amolven.hcp.core.api.Upload
import com.amolven.hcp.core.state.Pending
import com.amolven.hcp.core.sync.ChatSession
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
        val ok = client { respond("""{"hcp":"0.1","api":"/v1","domain":null,"registration":"open","insecure":true,"extra":1}""", HttpStatusCode.OK, json) }
        val d = HcpApi.discover(ok, ServerAddress.parse("chat.home.example")!!)
        assertEquals("https://chat.home.example/v1", d.api)
        assertTrue(d.insecure)
        assertTrue(d.registrationOpen)

        val down = client { respond("""{"hcp":"0.1","api":"http://chat.home.example/v1"}""", HttpStatusCode.OK, json) }
        assertFailsWith<HcpException> { HcpApi.discover(down, ServerAddress.parse("chat.home.example")!!) }
        val notHcp = client { respond("<html>", HttpStatusCode.OK) }
        assertFailsWith<HcpException> { HcpApi.discover(notHcp, ServerAddress.parse("chat.home.example")!!) }
    }

    @Test
    fun `errors carry the server's code, and 401 reports the session over once per call`() = runBlocking<Unit> {
        var signedOut = 0
        val api = HcpApi(client { error(HttpStatusCode.Unauthorized, "auth.required") }, "https://h/v1", "tok") { signedOut++ }
        val e = assertFailsWith<HcpException> { api.me() }
        assertEquals("auth.required", e.code)
        assertTrue(e.signedOut)
        assertEquals(1, signedOut)
        // Signing in (no token yet) never counts as being signed out.
        val anon = HcpApi(client { error(HttpStatusCode.Unauthorized, "auth.invalid") }, "https://h/v1", null) { signedOut++ }
        assertFailsWith<HcpException> { anon.login("a", "b", "Phone") }
        assertEquals(1, signedOut)
    }

    @Test
    fun `a send that fails with a server error is retried with the same txn`() = runBlocking<Unit> {
        val txns = mutableListOf<String>()
        val echo = r.message("msg.new", 0) // Asha's "Bring bread", txn t-second, from this device
        val http = client { req ->
            if (req.url.encodedPath.endsWith("/messages")) {
                txns += Hcp.json.parseToJsonElement(bodyOf(req)).jsonObject["txn"]!!.jsonPrimitive.content
                if (txns.size == 1) error(HttpStatusCode.ServiceUnavailable, "internal")
                else respond(Hcp.json.encodeToString(Message.serializer(), echo), HttpStatusCode.Created, json)
            } else error(HttpStatusCode.NotFound, "not_found")
        }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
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
    fun `a send the server refuses is marked failed, with its words`() = runBlocking<Unit> {
        val http = client { error(HttpStatusCode.Forbidden, "forbidden") }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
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
                    respond(Hcp.json.encodeToString(Message.serializer(), echo.copy(txn = "t-photo")), HttpStatusCode.Created, json)
                }
            }
        }
        val (store, _) = withContext(storeThread) { recordedStore(r) }
        val session = ChatSession(HcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
        val photo = object : Upload {
            override val name = "IMG_1.jpg"
            override val mime = "image/jpeg"
            override val size = 3L
            override fun open() = Buffer().apply { write(byteArrayOf(1, 2, 3)) }
        }
        withContext(storeThread) { session.send(r.direct, "", upload = photo, txn = "t-photo") }!!.join()
        assertEquals(listOf<Byte>(1, 2, 3), uploaded.toList())
        assertEquals("image/jpeg", uploadType)
        val payload = Hcp.json.parseToJsonElement(sent).jsonObject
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
        val session = ChatSession(HcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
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
        val session = ChatSession(HcpApi(http, "https://h/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {})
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
        val api = HcpApi(http, "https://h/v1", "tok")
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
        val e = assertFailsWith<HcpException> { HcpApi(http, "https://h/v1", "tok").openBridged("discord/123") }
        assertEquals("bridge.not_found", e.code)
        assertEquals(404, e.status)
    }
}
