package com.amolven.homewren.session

import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.net.AddressList
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.LocalRoute
import com.amolven.homewren.core.net.TlsCheck
import com.amolven.homewren.core.net.TlsPin
import com.amolven.homewren.core.net.TlsStatement
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import okhttp3.CertificatePinner
import okhttp3.Request
import java.io.File
import java.io.IOException
import java.net.InetAddress
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.Signature
import java.security.cert.X509Certificate
import java.util.Base64
import java.util.concurrent.CopyOnWriteArrayList
import javax.net.ssl.KeyManagerFactory
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket
import kotlin.concurrent.thread
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Reaching the server at a local address with its own certificate (spec §4.1), against real TLS on this computer. */
class ReachTest {
    /** A server with a self-signed certificate and a long-term key, answering discovery and `/tls-binding`. */
    private class Home(val key: KeyPair = KeyPairGenerator.getInstance("Ed25519").generateKeyPair(), var claims: List<String>? = null) : AutoCloseable {
        private val store = keystore()
        val spki: String = CertificatePinner.pin(store.getCertificate("k") as X509Certificate)
        val asked = CopyOnWriteArrayList<String>()
        private val socket: SSLServerSocket
        val origin: String get() = "https://127.0.0.1:${socket.localPort}"
        val pub: String = "ed25519:" + Base64.getUrlEncoder().withoutPadding().encodeToString(key.public.encoded.takeLast(32).toByteArray())
        val pin: TlsPin get() = TlsPin(pub)
        val route: LocalRoute get() = LocalRoute("pinned", origin, spki = listOf(spki))
        /** Discovery's api, when it should point elsewhere. */
        var api: String? = null
        /** The server's clock, in Unix seconds, and whether it is new enough to sign the phone's nonce. */
        var clock: () -> Long = { System.currentTimeMillis() / 1000 }
        var signsNonce = true
        /** What each answer takes, as over a weak signal. */
        var slowMs = 0L
        /** Connections open now. */
        val open = java.util.concurrent.atomic.AtomicInteger()

        init {
            val kmf = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply { init(store, "changeit".toCharArray()) }
            val ctx = SSLContext.getInstance("TLS").apply { init(kmf.keyManagers, null, null) }
            socket = ctx.serverSocketFactory.createServerSocket(0, 20, InetAddress.getByName("127.0.0.1")) as SSLServerSocket
            thread(isDaemon = true) {
                while (!socket.isClosed) {
                    val s = try { socket.accept() as SSLSocket } catch (e: IOException) { break }
                    thread(isDaemon = true) { runCatching { serve(s) } }
                }
            }
        }

        private fun serve(s: SSLSocket) = try { open.incrementAndGet(); answer(s) } finally { open.decrementAndGet() }

        private fun answer(s: SSLSocket) = s.use {
            val r = s.inputStream.bufferedReader()
            while (true) {
                val line = r.readLine() ?: return@use
                val path = line.split(" ")[1]
                val headers = generateSequence { r.readLine().takeIf { !it.isNullOrEmpty() } }.toList()
                asked += path + if (headers.any { it.startsWith("Authorization", true) }) " +token" else ""
                val body = when (path.substringBefore('?')) {
                    "/.well-known/hfcp" -> """{"hfcp":"0.1","api":"${api ?: "$origin/v1"}"}"""
                    "/v1/tls-binding" -> statement(path.substringAfter("nonce=", "").takeIf { signsNonce && it.isNotEmpty() })
                    else -> "{}"
                }
                Thread.sleep(slowMs)
                s.outputStream.write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ${body.length}\r\n\r\n$body".toByteArray())
                s.outputStream.flush()
            }
        }

        private fun sign(text: String): String = Base64.getUrlEncoder().withoutPadding()
            .encodeToString(Signature.getInstance("Ed25519").run { initSign(key.private); update(text.toByteArray()); sign() })

        private fun statement(nonce: String?): String {
            val now = clock()
            val spki = claims ?: listOf(spki)
            // The binding is what a real server exports; this JVM can't read it (as Android 10 can't), so any will do.
            val st = TlsStatement(host = "127.0.0.1", tls = "server", binding = "b", spki = spki, time = now, nonce = nonce)
            val fresh = if (nonce == null) "" else ""","nonce":"$nonce","nonce_sig":"${sign(st.nonceText())}""""
            return """{"v":1,"key":"$pub","fingerprint":"lies","host":"127.0.0.1","tls":"server","binding":"b","spki":[${spki.joinToString(",") { "\"$it\"" }}],"time":$now,"sig":"${sign(st.signedText())}"$fresh}"""
        }

        override fun close() = socket.close()

        private fun keystore(): KeyStore {
            val f = File.createTempFile("hfcp-reach", ".p12").apply { delete(); deleteOnExit() }
            val tool = File(System.getProperty("java.home"), "bin/keytool").path
            val p = ProcessBuilder(
                tool, "-genkeypair", "-alias", "k", "-keyalg", "EC", "-groupname", "secp256r1", "-dname", "CN=HFCP local access", "-validity", "30",
                "-storetype", "PKCS12", "-keystore", f.path, "-storepass", "changeit",
            ).redirectErrorStream(true).start()
            val out = p.inputStream.bufferedReader().readText()
            check(p.waitFor() == 0) { out }
            return KeyStore.getInstance("PKCS12").apply { f.inputStream().use { load(it, "changeit".toCharArray()) } }
        }
    }

    private fun allow(vararg h: Home) = HostAllowlist.app.signedIn(*h.map { it.origin }.toTypedArray())

    /**
     * The JDK's own TLS: Robolectric (the renders, when they run first in this JVM) leaves Conscrypt installed for
     * everyone, and that can't handshake on a desktop JDK 17.
     */
    private val removed = java.security.Security.getProviders().withIndex().filter { "onscrypt" in it.value.javaClass.name }
        .onEach { java.security.Security.removeProvider(it.value.name) }

    @AfterTest
    fun clear() {
        removed.forEach { java.security.Security.insertProviderAt(it.value, it.index + 1) }
        HostAllowlist.app.clear()
        Reach.way = null
    }

    @Test
    fun `the server at home is found and used`() = runBlocking {
        Home().use { home ->
            allow(home)
            val way = assertNotNull(Reach.probe(home.route, home.pin))
            assertEquals(TlsCheck.EndToEnd, way.tls?.check)
            assertEquals("${home.origin}/v1", way.api)
            assertTrue(home.asked.none { "token" in it }, "nothing secret before the check: ${home.asked}")
            // Only to that address, whatever it is asked for.
            assertFailsWith<IOException> { way.client.newCall(Request.Builder().url("https://127.0.0.1:1/v1/me").build()).execute() }
            // File URLs carry the public name; they are fetched here.
            Reach.publicApi = "https://chat.home.example/v1"
            Reach.way = way
            Reach.files.newCall(Request.Builder().url("https://chat.home.example/v1/f/a?sig=1").build()).execute().close()
            assertEquals("/v1/f/a?sig=1", home.asked.last())
        }
    }

    @Test
    fun `a server that answers slowly is still found, and one that isn't ours is left alone after`() = runBlocking {
        Home().use { home ->
            allow(home)
            home.slowMs = 2_700 // two questions: more than five seconds in all
            assertNotNull(Reach.probe(home.route, home.pin)).drop()
            home.slowMs = 0
            assertNull(Reach.probe(home.route, TlsPin("ed25519:" + "A".repeat(43))))
            for (i in 1..50) if (home.open.get() > 0) delay(50)
            assertEquals(0, home.open.get(), "connections left open")
        }
    }

    @Test
    fun `someone else at the address is not the server`() = runBlocking {
        Home().use { home ->
            Home().use { other ->
                allow(home, other)
                assertNotNull(Reach.probe(home.route, home.pin)) // the right server passes, so a refusal means something
                // The same IP address in another house: another certificate, so the handshake fails.
                assertNull(Reach.probe(home.route.copy(url = other.origin), home.pin))
                assertTrue(other.asked.none { "token" in it }, "asked ${other.asked}")
                // Its certificate got into the list somehow: it still can't sign with the server's key.
                assertNull(Reach.probe(other.route, home.pin))
                assertTrue(other.asked.none { "token" in it })
            }
            // A relay with its own certificate passing on the server's statements.
            Home(home.key, claims = listOf(home.spki)).use { relay ->
                allow(home, relay)
                assertNull(Reach.probe(relay.route, home.pin))
            }
            // The server's own address can't send the app elsewhere.
            home.api = "https://chat.evil.example/v1"
            assertNull(Reach.probe(home.route, home.pin))
        }
    }

    @Test
    fun `a server that lost its clock in a power cut is still the server`() = runBlocking {
        Home().use { home ->
            allow(home)
            home.clock = { 3600 } // 1970, and no internet to set it
            assertEquals(TlsCheck.EndToEnd, assertNotNull(Reach.probe(home.route, home.pin)).tls?.check)
            assertEquals(home.pub, Reach.identify(home.origin).key)
            // An older server signs no nonce: the certificate it proved is enough where the phone already knows it,
            // and not where it doesn't.
            home.signsNonce = false
            assertNotNull(Reach.probe(home.route, home.pin))
            assertFailsWith<NotVerifiedException> { Reach.identify(home.origin) }
        }
        Unit
    }

    @Test
    fun `the server's certificate came back with a new key`() = runBlocking {
        Home().use { home ->
            allow(home)
            val before = home.route.copy(spki = listOf("sha256/" + "A".repeat(43) + "="))
            val way = assertNotNull(Reach.probe(before, home.pin))
            assertEquals(listOf(home.spki), way.route?.spki)
            assertTrue(home.asked.none { "token" in it })
            // A relay with a certificate of its own, passing on the server's statements, is still refused.
            Home(home.key, claims = listOf(home.spki)).use { relay ->
                allow(home, relay)
                assertNull(Reach.probe(before.copy(url = relay.origin), home.pin))
            }
        }
    }

    @Test
    fun `a first sign-in at home shows who answers`() = runBlocking {
        Home().use { home ->
            HostAllowlist.app.beforeSignIn(home.origin)
            val id = Reach.identify(home.origin)
            assertEquals(home.pub, id.key)
            assertEquals(home.spki, id.spki)
            assertEquals(Ed25519.fingerprint(home.pub), id.fingerprint) // from the key, not the answer's "lies"
            assertTrue(Regex("([0-9a-f]{4}:){7}[0-9a-f]{4}").matches(id.fingerprint))
            assertEquals(id, Reach.identify(home.origin, expected = home.pub))
            assertFailsWith<NotVerifiedException> { Reach.identify(home.origin, expected = "ed25519:" + "A".repeat(43)) }
            Home(home.key, claims = listOf(home.spki)).use { relay ->
                HostAllowlist.app.beforeSignIn(relay.origin)
                assertFailsWith<NotVerifiedException> { Reach.identify(relay.origin) }
            }
            // The app's normal client never accepts such a certificate.
            HostAllowlist.app.beforeSignIn(home.origin)
            assertFailsWith<IOException> { Http.okhttp.newCall(Request.Builder().url(home.origin).build()).execute() }
        }
        Unit
    }

    @Test
    fun `the public name at a local address keeps its certificate check`() = runBlocking {
        Home().use { home ->
            val port = home.origin.substringAfterLast(':')
            HostAllowlist.app.signedIn("https://chat.home.example:$port")
            val route = LocalRoute("public_cert", "https://chat.home.example:$port", connect = "127.0.0.1:$port")
            assertNull(Reach.probe(route, home.pin)) // it dials 127.0.0.1, and refuses the self-signed certificate
            assertTrue(home.asked.isEmpty())
        }
    }

    @Test
    fun `which address wins`() = runBlocking {
        suspend fun after(ms: Long, v: String?): String? { delay(ms); return v }
        assertEquals("lan", Reach.choose(listOf(suspend { after(200, "lan") }), { "public" }))
        assertEquals("public", Reach.choose(listOf(suspend { after(3000, "lan") }), { "public" }))
        assertEquals("public", Reach.choose(listOf(suspend { null }), { "public" }))
        assertEquals("lan", Reach.choose(listOf(suspend { after(1500, "lan") }), { awaitCancellation() })) // no internet
        assertEquals("vpn", Reach.choose(listOf(suspend { awaitCancellation() }, suspend { after(50, "vpn") }), { null }))
        assertNull(Reach.choose(listOf(suspend { null }), { null }))
        assertNull(Reach.choose(emptyList<suspend () -> String?>(), { null }))
    }

    @Test
    fun `the address signed in at is found with nothing but mobile data`() = runBlocking {
        Home().use { home ->
            allow(home)
            val user = com.amolven.homewren.core.api.User(addr = "heidi")
            val at = SavedSession(home.origin, "${home.origin}/v1", "token", "d", "heidi", user, com.amolven.homewren.core.api.Discovery("0.1"), home.pin, listOf(home.route))
            assertEquals(home.origin, assertNotNull(Reach.pick(at, emptyList())).origin)
        }
    }

    @Test
    fun `a VPN in the way is recognised`() {
        assertTrue(Reach.isForbidden(IOException("x", java.net.SocketException("Binding socket to network 101 failed: EPERM (Operation not permitted)"))))
        assertTrue(Reach.isForbidden(java.net.ConnectException("failed to connect: connect failed: EACCES (Permission denied)")))
        assertFalse(Reach.isForbidden(java.net.ConnectException("connect failed: ECONNREFUSED (Connection refused)")))
    }

    @Test
    fun `signing in at home adopts the public address`() {
        val lan = LocalRoute("pinned", "https://192.168.1.10:8443", spki = listOf("sha256/a"))
        val name = LocalRoute("public_cert", "https://chat.home.example", connect = "192.168.1.10:443")
        val s = SavedSession(lan.url, "${lan.url}/v1", "t", "d_1", "alice", User(addr = "alice"), Discovery(hfcp = "0.1"), TlsPin("ed25519:k"), listOf(lan))
        val list = AddressList("ed25519:k", public = "https://chat.home.example", api = "https://chat.home.example/v1", addresses = listOf(lan, name))
        val got = s.adopting(list)
        assertEquals("https://chat.home.example", got.origin)
        assertEquals("https://chat.home.example/v1", got.api)
        assertEquals(listOf(lan, name), got.routes)
        assertEquals(got, got.adopting(list))
        // Another server's list, an api elsewhere, or a server with no public address: it stays where it is.
        assertEquals(s.origin, s.adopting(list.copy(key = "ed25519:x")).origin)
        assertEquals(s.origin, s.adopting(list.copy(api = "https://evil.example/v1")).origin)
        assertEquals(listOf(lan), s.adopting(list.copy(public = null, api = null, addresses = listOf(lan))).routes)
        assertEquals(s, s.adopting(list.copy(key = "ed25519:x", addresses = emptyList())))
        // No public address: it stays where it is, and learns what file URLs begin with.
        val home = s.adopting(list.copy(public = null, api = "https://localhost:8443/v1"))
        assertEquals(s.origin to "https://localhost:8443/v1", home.origin to home.files)
        assertEquals(null, got.files)
        // At an address the server doesn't list: it moves too, or the phone is cut off away from home, and keeps the
        // way that works, also after the next list.
        val other = LocalRoute("pinned", "https://homewren.lan:8443", spki = listOf("sha256/a"))
        val named = s.copy(origin = other.url, api = "${other.url}/v1", routes = listOf(other)).adopting(list)
        assertEquals("https://chat.home.example", named.origin)
        assertEquals(listOf(lan, name, other.copy(kept = true)), named.routes)
        assertEquals(named, named.adopting(list))
        assertEquals(listOf(lan, name, other), named.adopting(list.copy(addresses = listOf(lan, name, other))).routes)
        // Signed in at the public address: that stays.
        val pub = s.copy(origin = "https://chat.home.example", api = "https://chat.home.example/v1", routes = emptyList())
        assertEquals(pub.copy(routes = listOf(lan, name)), pub.adopting(list))
    }

    @Test
    fun `sessions saved by older versions still open`() {
        val old = """{"origin":"https://chat.home.example","api":"https://chat.home.example/v1","token":"t","deviceId":"d_1","username":"alice","user":{"id":"u_1","addr":"alice"},"discovery":{"hfcp":"0.1"}}"""
        val s = com.amolven.homewren.core.api.Hfcp.json.decodeFromString(SavedSession.serializer(), old)
        assertEquals(emptyList(), s.routes)
        assertNull(s.tlsPin)
    }
}
