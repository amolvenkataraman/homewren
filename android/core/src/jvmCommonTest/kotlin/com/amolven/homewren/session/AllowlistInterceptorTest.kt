package com.amolven.homewren.session

import com.amolven.homewren.core.net.ForeignHostException
import com.amolven.homewren.core.net.HostAllowlist
import okhttp3.Call
import okhttp3.EventListener
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import java.net.InetSocketAddress
import java.net.Proxy
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertTrue

/** The OkHttp side of the host allowlist: what the API, images and LiveKit's signalling all go through. */
class AllowlistInterceptorTest {
    private val allow = HostAllowlist()
    private val events = mutableListOf<String>()

    private val client = OkHttpClient.Builder()
        .proxy(Proxy.NO_PROXY) // a build machine behind a proxy would look nothing up itself
        .addInterceptor(AllowlistInterceptor(allow))
        .eventListener(object : EventListener() {
            override fun dnsStart(call: Call, domainName: String) { events += "dns $domainName" }
            override fun connectStart(call: Call, inetSocketAddress: InetSocketAddress, proxy: Proxy) { events += "connect $inetSocketAddress" }
        })
        .build()

    @AfterTest
    fun reset() = HostAllowlist.app.clear()

    private fun get(url: String) = client.newCall(Request.Builder().url(url).build()).execute()

    @Test
    fun `a foreign host is refused before any lookup or connection`() {
        allow.signedIn("https://chat.home.example/v1")
        for (url in listOf("https://fonts.example.net/css2", "https://cloud-api.livekit.io/api/v1", "http://chat.home.example/v1/me")) {
            assertFailsWith<ForeignHostException> { get(url) }
        }
        assertEquals(emptyList(), events, "nothing left the phone: no DNS lookup, no connection")
    }

    @Test
    fun `a WebSocket to a foreign host is refused the same way`() {
        allow.signedIn("https://chat.home.example/v1")
        val done = CountDownLatch(1)
        var failure: Throwable? = null
        client.newWebSocket(Request.Builder().url("wss://relay.example.net/rtc").build(), object : WebSocketListener() {
            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                failure = t
                done.countDown()
            }
        })
        assertTrue(done.await(5, TimeUnit.SECONDS))
        assertIs<ForeignHostException>(failure)
        assertEquals(emptyList(), events)
    }

    @Test
    fun `the server's own origin is let through to the network`() {
        allow.signedIn("https://chat.home.example.invalid/v1")
        // .invalid never resolves (RFC 6761): getting as far as the DNS lookup is the proof it was let through.
        val e = runCatching { get("https://chat.home.example.invalid/v1/me") }.exceptionOrNull()
        assertFalse(e is ForeignHostException)
        assertEquals(listOf("dns chat.home.example.invalid"), events)
    }

    @Test
    fun `the app's shared client checks every request and follows no redirects`() {
        assertTrue(Http.okhttp.interceptors.any { it is AllowlistInterceptor })
        assertFalse(Http.okhttp.followRedirects)
        assertFalse(Http.okhttp.followSslRedirects)
        HostAllowlist.app.clear()
        assertFailsWith<ForeignHostException> { Http.okhttp.newCall(Request.Builder().url("https://chat.home.example/v1/me").build()).execute() }
    }
}
