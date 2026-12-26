package com.amolven.homewren.core

import com.amolven.homewren.core.api.Hfcp.configure
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.sync.ChatSession
import io.ktor.client.HttpClient
import io.ktor.client.engine.okhttp.OkHttp
import io.ktor.client.request.header
import io.ktor.client.request.request
import io.ktor.client.request.setBody
import io.ktor.client.statement.bodyAsText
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
 * Against a running homewren, when one is named (skipped otherwise):
 *
 *     HOMEWREN_TEST_SERVER=http://127.0.0.1:8090 ./gradlew :core:test
 *
 * Registers two fresh users and checks the real WebSocket path end to end: auth and sync frames, a message from
 * the other person, our own send matched by txn, typing, a disappearing message, and signing out on the server.
 * With HOMEWREN_TEST_ADMIN=name:password, also polls, lists, pins, send later, a child's account and limits (the server must
 * have no other child's account, and allow signing up).
 * With HOMEWREN_TEST_SERVER_2, the same server at another address (http://127.0.0.2:8090), also moving between the two.
 */
class LiveServerTest {
    private val server = System.getenv("HOMEWREN_TEST_SERVER")?.takeIf { it.isNotBlank() }

    @Test
    fun `the WebSocket follows a real server`() {
        val address = ServerAddress.parse(server ?: return) ?: error("bad HOMEWREN_TEST_SERVER")
        runBlocking { withTimeout(60_000) { live(address) } }
    }

    private suspend fun live(address: ServerAddress) {
        val http = HttpClient(OkHttp) { configure() }
        val disc = HfcpApi.discover(http, address)
        val anon = HfcpApi.anonymous(http, disc.api)
        val sfx = (1..6).map { ('a'..'z').random() }.joinToString("")
        anon.register("ann$sfx", "password123", "Ann")
        anon.register("ben$sfx", "password123", "Ben")
        val ann = anon.login("ann$sfx", "password123", "Test phone")
        val ben = anon.login("ben$sfx", "password123", "Test laptop")
        val benApi = HfcpApi(http, disc.api, ben.token)

        val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        var signedOut = false
        val store = ChatStore()
        val session = ChatSession(HfcpApi(http, disc.api, ann.token) { signedOut = true }, store, scope, storeThread, { signedOut = true })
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
        HfcpApi(http, disc.api, ann.token).logout()
        waitFor("signed out") { signedOut }
        assertTrue(signedOut)
        scope.cancel()
    }

    @Test
    fun `cards, a child's account and limits on a real server`() {
        val address = ServerAddress.parse(server ?: return) ?: error("bad HOMEWREN_TEST_SERVER")
        val (root, password) = (System.getenv("HOMEWREN_TEST_ADMIN")?.takeIf { it.isNotBlank() } ?: return).split(":", limit = 2)
        runBlocking { withTimeout(60_000) { cards(address, root, password) } }
    }

    private suspend fun cards(address: ServerAddress, rootName: String, rootPassword: String) {
        val http = HttpClient(OkHttp) { configure() }
        val disc = HfcpApi.discover(http, address)
        val anon = HfcpApi.anonymous(http, disc.api)
        val sfx = (1..6).map { ('a'..'z').random() }.joinToString("")
        val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        val names = listOf("alice", "bob", "grace").map { it + sfx }
        names.forEach { anon.register(it, "password123", it.dropLast(6).replaceFirstChar(Char::uppercase)) }
        suspend fun signIn(name: String, password: String): ChatSession {
            val r = anon.login(name, password, "Test phone")
            val store = ChatStore()
            val session = ChatSession(HfcpApi(http, disc.api, r.token), store, scope, storeThread, {})
            withContext(storeThread) { store.setIdentity(r.user, r.device.id, disc) }
            session.bootstrap()
            session.loadLater()
            session.loadChildren(new = false)
            session.sync.start()
            waitFor("$name live") { session.sync.state.value == ConnState.Live }
            return session
        }
        val (alice, bob, grace) = names.map { signIn(it, "password123") }
        val root = HfcpApi(http, disc.api, anon.login(rootName, rootPassword, "Test admin").token)
        val conv = alice.api.createConversation("group", listOf(names[1], names[2]), "Family").id
        suspend fun <T> ChatSession.see(block: ChatStore.() -> T): T = withContext(storeThread) { store.block() }
        suspend fun ChatSession.card(type: String) = see { entry(conv)?.messages?.lastOrNull { it.type == type } }

        // A poll: Bob's vote reaches Alice, who closes it.
        alice.sendPoll(conv, "p1", "Dinner?", listOf("Pizza", "Curry"), multiple = false)
        waitFor("the poll") { bob.card("msg.poll") != null }
        bob.vote(bob.card("msg.poll")!!, listOf(1))
        waitFor("Bob's vote") { alice.card("msg.poll")?.poll?.options?.get(1)?.votes == listOf(names[1]) }
        alice.closePoll(alice.card("msg.poll")!!)
        waitFor("the poll closed") { bob.card("msg.poll")?.poll?.closed == true }

        // A list both change: an item added, one ticked, the ticked ones cleared.
        alice.sendList(conv, "l1", "Shopping", listOf("Milk", "Eggs"))
        waitFor("the list") { bob.card("msg.list") != null }
        bob.putItem(bob.card("msg.list")!!, "bread-1", com.amolven.homewren.core.api.ItemChange(text = "Bread"))
        val milk = bob.card("msg.list")!!.list!!.items.first { it.text == "Milk" }
        bob.putItem(bob.card("msg.list")!!, milk.id, com.amolven.homewren.core.api.ItemChange(done = true))
        waitFor("the ticked list") { alice.card("msg.list")?.list?.items?.map { it.text to it.done } == listOf("Milk" to true, "Eggs" to false, "Bread" to false) }
        alice.removeItems(alice.card("msg.list")!!, listOf(milk.id), ticked = true)
        waitFor("the cleared list") { bob.card("msg.list")?.list?.items?.map { it.text } == listOf("Eggs", "Bread") }

        // Pins reach the others, and go again.
        val list = alice.card("msg.list")!!.id
        alice.pin(list, true)
        waitFor("the pin") { bob.see { entry(conv)!!.pinned.map { it.id } } == listOf(list) }
        alice.pin(list, false)
        waitFor("no pin") { bob.see { entry(conv)!!.pinned.isEmpty() } }

        // Send later: it waits only with Alice, takes a change, and goes out when its time is now.
        val soon = kotlinx.datetime.Clock.System.now()
        alice.sendLater(conv, "s1", soon.plus(kotlin.time.Duration.parse("2h")), "Happy birthday")
        waitFor("a waiting message") { alice.see { later.singleOrNull()?.text } == "Happy birthday" }
        assertTrue(bob.see { later.isEmpty() })
        alice.changeLater(alice.see { later.single().id }, soon.plus(kotlin.time.Duration.parse("3h")), "Happy birthday, Grace")
        assertEquals("Happy birthday, Grace", alice.see { later.single().text })
        alice.changeLater(alice.see { later.single().id }, soon)
        waitFor("the message sent later") { bob.see { entry(conv)!!.messages.any { it.body?.text == "Happy birthday, Grace" } } }
        waitFor("nothing waiting") { alice.see { later.isEmpty() } }
        alice.sendLater(conv, "s2", soon.plus(kotlin.time.Duration.parse("2h")), "Never")
        alice.cancelLater(alice.see { later.single().id })
        assertTrue(alice.see { later.isEmpty() })

        // A bot: Bob runs its command, presses its button, and mentions it.
        suspend fun raw(method: String, path: String, token: String, body: String = ""): String {
            val r = http.request(disc.api + path) {
                this.method = io.ktor.http.HttpMethod.parse(method)
                header("Authorization", "Bearer $token")
                if (body.isNotEmpty()) {
                    header("Content-Type", "application/json")
                    setBody(body)
                }
            }
            check(r.status.value < 300) { "$method $path: ${r.status} ${r.bodyAsText()}" }
            return r.bodyAsText()
        }
        val botAddr = "chores$sfx"
        val made = raw("POST", "/bots", root.token!!, """{"username":"$botAddr","display_name":"Chores"}""")
        val botToken = Regex("\"token\":\\s*\"([^\"]+)\"").find(made)!!.groupValues[1]
        raw("PUT", "/bots/$botAddr/commands", botToken, """[{"name":"chores","description":"Who does what","options":[{"name":"day","description":"Which day","type":"text","required":true}]}]""")
        // Only its owner, in a chat of theirs, can bring a bot in.
        val withBot = root.createConversation("group", listOf(names[0], names[1]), "Chores").id
        root.addMember(withBot, botAddr)
        waitFor("the bot") { bob.see { entry(withBot)?.info?.members?.any { it.addr == botAddr && it.kind == "bot" } == true } }
        val command = bob.commands(withBot).single()
        assertEquals("chores", command.name)
        suspend fun asked(kind: String): String {
            var id: String? = null
            waitFor("the bot to be asked") {
                val events = raw("GET", "/events?after=0", botToken)
                val all = Regex("\"(i_[0-9a-f]+)\"").findAll(events).map { it.groupValues[1] }.distinct().toList()
                id = all.lastOrNull { i -> events.substringAfter("\"$i\"").take(300).contains("\"$kind\"") || events.substringBefore("\"$i\"").takeLast(60).contains("\"$kind\"") }
                id != null
            }
            return id!!
        }
        bob.runCommand(withBot, "cmd1", command, com.amolven.homewren.core.api.Bots.fill(command, mapOf("day" to "Monday")).options)
        assertEquals(1, bob.see { interactionsIn(withBot).size })
        raw("POST", "/interactions/${asked("command")}/respond", botToken, """{"type":"message","message":{"type":"msg.text","body":{"text":"Monday: Grace"},"actions":[{"id":"done","label":"Done","style":"primary"}]}}""")
        waitFor("the answer") { bob.see { interactionsIn(withBot).isEmpty() && entry(withBot)!!.messages.any { it.interaction?.command == "chores" } } }
        val answer = bob.see { entry(withBot)!!.messages.last { it.interaction != null } }
        assertEquals(listOf("Done"), answer.actions?.map { it.label })
        bob.pressButton(answer, "done")
        raw("POST", "/interactions/${asked("action")}/respond", botToken, """{"type":"update","message":{"body":{"text":"Done by Bob"},"actions":[]}}""")
        waitFor("the button gone") { bob.see { interactionsIn(withBot).isEmpty() && entry(withBot)!!.message(answer.id)?.actions.isNullOrEmpty() } }
        withContext(storeThread) { bob.send(withBot, "@Chores thanks", txn = "men1") }!!.join()
        waitFor("the mention") { alice.see { entry(withBot)!!.messages.any { m -> m.body?.spans?.any { it.t == "mention" && it.addr == botAddr } == true } } }

        // Limits: no calls outside this server, and Bob's app hears of it.
        val friend = com.amolven.homewren.core.api.AccountLimits.friend
        assertEquals(friend, root.setLimits(names[1], "verified", friend).limits)
        root.adminSettings().newAccounts?.let { assertEquals(it, root.setNewAccounts(it).newAccounts) }
        assertEquals(friend, bob.api.me().limits)

        // Grace becomes a child's account with Alice as guardian.
        root.markChild(names[2], "approved", listOf(names[0]), "UTC")
        try {
            waitFor("Alice's child") { alice.see { children.map { it.addr } } == listOf(names[2]) }
            waitFor("Grace's rules") { grace.see { myChild?.stage } == "approved" }
            // She asks for Bob as her trusted adult; Alice hears of it and says yes.
            grace.changeChildren { askTrusted(names[1]) }
            waitFor("the question") { alice.see { approvals.singleOrNull()?.trust } == true }
            val ask = alice.see { approvals.single() }
            alice.changeChildren { decide(ask, "approve") }
            waitFor("the trusted adult") { grace.see { myChild!!.trusted.map { it.addr } } == listOf(names[1]) }
            assertTrue(alice.see { approvals.isEmpty() })
            // Quiet hours around now: she can still write to Alice, and to Bob until Alice takes him away.
            val withBob = grace.api.createConversation("direct", listOf(names[1])).id
            val withAlice = grace.api.createConversation("direct", listOf(names[0])).id
            fun clock(hours: Int) = "%02d:00".format((java.time.Instant.now().atOffset(java.time.ZoneOffset.UTC).hour + hours + 24) % 24)
            alice.changeChildren {
                updateChild(names[2], kotlinx.serialization.json.buildJsonObject {
                    put("quiet", com.amolven.homewren.core.api.QuietTimes(clock(-2), clock(3)).json())
                    put("time_zone", kotlinx.serialization.json.JsonPrimitive("UTC"))
                })
            }
            waitFor("quiet hours") { grace.see { myChild!!.quiet.now } }
            assertTrue(grace.see { !hushed(entry(withBob)!!) && !hushed(entry(withAlice)!!) })
            alice.changeChildren { removeTrusted(names[2], names[1]) }
            waitFor("the news") { grace.see { myChild!!.trustRemoved?.let { it.addr to it.by?.addr } } == names[1] to names[0] }
            assertTrue(grace.see { hushed(entry(withBob)!!) && !hushed(entry(withAlice)!!) })
            val refused = runCatching { grace.api.send(withBob, buildSend("g1", "still up")) }.exceptionOrNull() as? com.amolven.homewren.core.api.HfcpException
            assertEquals("quiet.hours", refused?.code)
            grace.api.send(withAlice, buildSend("g2", "good night"))
        } finally {
            root.unmarkChild(names[2])
        }
        waitFor("no rules") { grace.see { myChild == null } && alice.see { children.isEmpty() } }
        scope.cancel()
    }

    /**
     * §4.1: moving back and forth between two addresses while both people write, with every third answer lost on its
     * way back: nothing is missing, doubled or out of order.
     */
    @Test
    fun `moving between addresses loses and doubles nothing`() {
        val one = ServerAddress.parse(server ?: return) ?: error("bad HOMEWREN_TEST_SERVER")
        val two = ServerAddress.parse(System.getenv("HOMEWREN_TEST_SERVER_2")?.takeIf { it.isNotBlank() } ?: return) ?: error("bad HOMEWREN_TEST_SERVER_2")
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
        val disc = HfcpApi.discover(http, one)
        val anon = HfcpApi.anonymous(http, disc.api)
        val sfx = (1..6).map { ('a'..'z').random() }.joinToString("")
        anon.register("alice$sfx", "password123", "Alice")
        anon.register("bob$sfx", "password123", "Bob")
        val alice = anon.login("alice$sfx", "password123", "Test phone")
        val bob = HfcpApi(http, disc.api, anon.login("bob$sfx", "password123", "Test laptop").token)
        val conv = bob.createConversation("direct", listOf("alice$sfx"))

        val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        val store = ChatStore()
        val api = HfcpApi(lossy, disc.api, alice.token)
        val session = ChatSession(api, store, scope, storeThread, {})
        withContext(storeThread) { store.setIdentity(alice.user, alice.device.id, disc) }
        session.bootstrap()
        session.sync.start()
        waitFor("live") { session.sync.state.value == ConnState.Live }

        val ends = listOf(HfcpApi.Endpoint(lossy, disc.api), HfcpApi.Endpoint(lossy, two.origin + "/v1"))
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
        val address = ServerAddress.parse(server ?: return) ?: error("bad HOMEWREN_TEST_SERVER")
        runBlocking { withTimeout(120_000) { away(address) } }
    }

    private suspend fun away(address: ServerAddress) {
        val http = HttpClient(OkHttp) { configure() }
        val disc = HfcpApi.discover(http, address)
        val anon = HfcpApi.anonymous(http, disc.api)
        val sfx = (1..6).map { ('a'..'z').random() }.joinToString("")
        anon.register("ann$sfx", "password123", "Ann")
        anon.register("ben$sfx", "password123", "Ben")
        val ann = anon.login("ann$sfx", "password123", "Test phone")
        val ben = HfcpApi(http, disc.api, anon.login("ben$sfx", "password123", "Test laptop").token)
        val conv = ben.createConversation("direct", listOf("ann$sfx"))

        val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        val store = ChatStore()
        val api = HfcpApi(http, disc.api, ann.token)
        val session = ChatSession(api, store, scope, storeThread, {})
        withContext(storeThread) { store.setIdentity(ann.user, ann.device.id, disc) }
        session.bootstrap()
        session.sync.start()
        waitFor("live") { session.sync.state.value == ConnState.Live }

        // Out of reach: what she writes waits, what he writes piles up, past what one answer carries.
        api.endpoint = HfcpApi.Endpoint(http, "http://127.0.0.1:1/v1")
        session.sync.reconnect()
        withContext(storeThread) { session.send(conv.id, "from the train", txn = "train") }
        repeat(450) { ben.send(conv.id, buildSend("p-$it", "while away $it")) }
        waitFor("offline") { session.sync.state.value != ConnState.Live }
        assertEquals(1, withContext(storeThread) { store.entry(conv.id)!!.pending.size })
        api.endpoint = HfcpApi.Endpoint(http, disc.api)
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
        val upload = object : com.amolven.homewren.core.api.Upload {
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
