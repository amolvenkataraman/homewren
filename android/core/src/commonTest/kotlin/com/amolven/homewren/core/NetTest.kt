package com.amolven.homewren.core

import com.amolven.homewren.core.api.Hfcp.configure
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.api.isNetwork
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.net.ForeignHostException
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.Urls
import io.ktor.client.HttpClient
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.client.request.get
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** "A secure channel, not a wiretap": the app contacts its own server and the media server that server names, nothing else. */
class NetTest {
    @Test
    fun `urls parse as the checks need them`() {
        val u = Urls.parse("https://Chat.Home.example:8443/v1/sync?x=1")!!
        assertEquals("https", u.scheme)
        assertEquals("chat.home.example", u.host)
        assertEquals(8443, u.port)
        assertEquals(443, Urls.parse("wss://chat.home.example/v1/ws")!!.port)
        assertEquals("fd00::1", Urls.parse("http://[fd00::1]:8080/")!!.host)
        val turn = Urls.parse("turn:media.home.example:3478?transport=udp")!!
        assertEquals("media.home.example", turn.host)
        assertFalse(turn.hierarchical)
        assertEquals("stun.l.google.com", Urls.parse("stun:stun.l.google.com:19302")!!.host)
        assertNull(Urls.parse("https://exa mple.com"))
        assertNull(Urls.parse("https://example.com:99999"))
        assertNull(Urls.parse("no scheme"))
    }

    @Test
    fun `before sign-in only the typed host is allowed`() {
        val a = HostAllowlist()
        assertFalse(a.allows("https://chat.home.example/.well-known/hfcp"), "nothing before anything is typed")
        a.beforeSignIn(ServerAddress.parse("chat.home.example")!!.origin)
        assertTrue(a.allows("https://chat.home.example/.well-known/hfcp"))
        assertTrue(a.allows("https://chat.home.example:8443/v1/auth/login"), "discovery may name another port on the same host")
        assertFalse(a.allows("https://evil.example/v1/auth/login"))
        assertFalse(a.allows("https://chat.home.example.evil.example/"))
        assertFalse(a.allowMedia("wss://media.home.example"), "nothing widens the list before sign-in")
        assertFalse(a.allows("wss://media.home.example/rtc"))
    }

    @Test
    fun `signed in, the server's origins and its media host are allowed and nothing else`() {
        val a = HostAllowlist()
        a.signedIn("https://chat.home.example", "https://chat.home.example/v1")
        assertTrue(a.allows("https://chat.home.example/v1/sync"))
        assertTrue(a.allows("wss://chat.home.example/v1/ws"), "the WebSocket is the API origin with wss")
        assertTrue(a.allows("https://chat.home.example:443/v1/media/x"))
        assertFalse(a.allows("http://chat.home.example/v1/sync"), "a different scheme is a different origin")
        assertFalse(a.allows("https://chat.home.example:8443/v1/sync"), "a different port is a different origin")
        assertFalse(a.allows("https://fonts.example.net/css"))
        assertFalse(a.allows("wss://media.home.example/rtc"), "the media server only once the server names it")

        assertTrue(a.allowMedia("wss://media.home.example:7880"))
        assertTrue(a.allows("wss://media.home.example:7880/rtc?access_token=x"))
        assertTrue(a.allows("https://media.home.example:7880/rtc/validate"), "LiveKit validates over https on the same host")
        assertFalse(a.allows("https://cloud-api.livekit.io/api/v1"))
        assertFalse(a.allows("ftp://chat.home.example/"))
        assertFalse(a.allows("not a url"))

        a.signedIn("https://chat.home.example", "https://chat.home.example/v1")
        assertTrue(a.allows("wss://media.home.example:7880/rtc"), "the same server again keeps its media host")
        a.signedIn("https://other.home.example")
        assertFalse(a.allows("wss://media.home.example:7880/rtc"), "another server starts over")
        a.clear()
        assertFalse(a.allows("https://other.home.example/v1/sync"), "signed out: nothing")
    }

    @Test
    fun `ICE servers must be on the server's or the media server's host`() {
        val a = HostAllowlist()
        a.signedIn("https://chat.home.example/v1")
        a.allowMedia("wss://media.home.example:7880")
        assertTrue(a.allowsIce("turn:media.home.example:3478?transport=udp"))
        assertTrue(a.allowsIce("stun:chat.home.example:3478"))
        assertTrue(a.allowsIce("turns:media.home.example:5349"))
        assertFalse(a.allowsIce("stun:stun.l.google.com:19302"))
        assertFalse(a.allowsIce("stun:stun1.l.google.com:19302"))
        assertFalse(a.allowsIce("turn:global.turn.twilio.com:3478?transport=udp"))
        assertFalse(a.allowsIce("https://media.home.example"), "not an ICE URI")
        assertFalse(a.allowsIce("stun:"))
    }

    @Test
    fun `the Ktor client refuses a foreign host before sending anything`() = runTest {
        var sent = 0
        val allow = HostAllowlist().apply { signedIn("https://chat.home.example/v1") }
        val http = HttpClient(MockEngine {
            sent++
            respond("{}", HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, "application/json"))
        }) { configure(allow) }
        http.get("https://chat.home.example/v1/me")
        assertEquals(1, sent)
        val e = assertFailsWith<ForeignHostException> { http.get("https://tracker.example/collect?id=1") }
        assertEquals(1, sent, "the refused request never reached the engine")
        assertFalse(e.isNetwork, "refused is not a network failure: no retry loop")
        assertFalse(e.message!!.contains("id=1"), "the query string isn't logged")
        assertTrue(e.userMessage("chat.home.example").contains("only talks to your own server"))

        // Discovery: a typed address only reaches that host.
        allow.beforeSignIn("https://chat.home.example")
        val api = HfcpApi(http, "https://elsewhere.example/v1", null)
        assertFailsWith<ForeignHostException> { api.me() }
    }
}
