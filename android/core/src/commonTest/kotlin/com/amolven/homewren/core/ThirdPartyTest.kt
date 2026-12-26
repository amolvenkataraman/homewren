package com.amolven.homewren.core

import com.amolven.homewren.core.api.BlockedHost
import com.amolven.homewren.core.api.BlockedHosts
import com.amolven.homewren.core.api.Hfcp.configure
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.cache.Cache
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.ThirdPartyHostException
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.homewren.core.net.isThirdPartyRefusal
import io.ktor.client.HttpClient
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.client.request.get
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Spec §5.4: listed third-party hosts are refused like plaintext, on top of the host allowlist. */
class ThirdPartyTest {
    private val spec = """
        { "version": "test.1",
          "categories": { "push": {"action": "refuse", "why": "Vendor push."},
                          "rtc": {"action": "refuse", "why": "Public STUN/TURN and hosted media."},
                          "bigtech": {"action": "refuse", "why": "Big tech."},
                          "relay": {"action": "warn", "level": "middleman", "why": "Tunnels: the provider is in the path."},
                          "cloud": {"action": "warn", "level": "middleman", "why": "Cloud infrastructure."} },
          "hosts": { "push": ["fcm.vendorapis.example", "push.apple.com"],
                     "rtc": ["livekit.cloud", "twilio.com"],
                     "bigtech": ["vendorapis.example", "Example-Cloud.COM."],
                     "relay": ["ts.net", "trycloudflare.com"],
                     "cloud": ["amazonaws.com"] },
          "proxy_headers": ["cf-ray"] }
    """.trimIndent()

    private fun list() = ThirdPartyList { spec }

    @AfterTest
    fun reset() = ThirdPartyList.app.setServer(null)

    @Test
    fun `an entry matches its domain and every subdomain, however the host is written`() {
        val l = list()
        assertEquals("test.1", l.version)
        assertEquals("push", l.match("fcm.vendorapis.example")?.category)
        assertEquals("push", l.match("FCM.VendorAPIs.Example.")?.category, "case and a trailing dot")
        assertEquals("push", l.match("fcm.vendorapis.example:443")?.category, "a port")
        assertEquals("bigtech", l.match("installations.vendorapis.example")?.category, "a subdomain of a listed parent")
        assertEquals("rtc", l.match("project-x.livekit.cloud")?.category)
        assertEquals("rtc", l.match("global.turn.twilio.com")?.category)
        assertNotNull(l.match("example-cloud.com"), "the list's own spelling is normalised too")
        assertNotNull(l.match("https://api.push.apple.com/3/device"), "a URL")
        assertNull(l.match("chat.home.example"))
        assertNull(l.match("nottwilio.com"), "a suffix that isn't a whole label")
        assertNull(l.match("twilio.com.home.example"), "a listed name as a prefix")
        assertNull(l.match("vendorapis"), "the bare label")
        assertNull(l.match(""))
    }

    @Test
    fun `IP literals match only themselves, brackets and ports aside`() {
        val l = list()
        l.setServer(BlockedHosts("s.1", hosts = listOf(BlockedHost("2001:db8::1", "relay", custom = true), BlockedHost("203.0.113.9", "relay", custom = true))))
        assertNotNull(l.match("[2001:db8::1]:8443"))
        assertNotNull(l.match("[2001:DB8::1]"))
        assertNotNull(l.match("203.0.113.9:7882"))
        assertNull(l.match("113.9"), "no suffix matching inside an address")
        assertNull(l.match("[2001:db8::2]"))
    }

    @Test
    fun `the effective list is the built-in one plus the server's, which can only add`() {
        val l = list()
        val builtIn = l.size
        assertNull(l.match("relay.home-isp.example"))
        l.setServer(BlockedHosts("2026-12-14.1+2", hosts = listOf(
            BlockedHost("fcm.vendorapis.example", "push"),               // also built in
            BlockedHost("home-isp.example", "relay", custom = true), // the admin's addition
        )))
        assertEquals("relay", l.match("relay.home-isp.example")?.category)
        assertTrue(l.match("relay.home-isp.example")!!.custom)
        assertEquals(builtIn + 1, l.size)
        assertEquals(1, l.extra)
        assertEquals("2026-12-14.1+2", l.version)
        l.setServer(BlockedHosts(hosts = emptyList()))
        assertNotNull(l.match("fcm.vendorapis.example"), "a server can't remove a built-in entry")
        l.setServer(null)
        assertNull(l.match("relay.home-isp.example"), "signed out: the built-in list only")
    }

    @Test
    fun `the shipped list is the spec's`() {
        val app = ThirdPartyList.app
        assertTrue(app.builtInVersion.isNotBlank())
        assertTrue(app.size > 100)
        for (h in listOf("api.push.apple.com", "my-project.livekit.cloud", "google.com", "stun.l.google.com", "www.gstatic.com")) {
            assertNotNull(app.refusing(h), h)
        }
        for (h in listOf("laptop.tail1234.ts.net", "x.trycloudflare.com", "bucket.s3.amazonaws.com")) {
            assertNull(app.refusing(h), h)
            assertNotNull(app.warning(h), h)
        }
        assertNull(app.match("chat.home.example"))
    }

    @Test
    fun `a listed server is refused at sign-in before any request`() = runTest {
        var sent = 0
        val http = HttpClient(MockEngine {
            sent++
            respond("""{"hfcp":"0.1","api":"https://chat.home.example/v1"}""", HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, "application/json"))
        }) { configure() }
        val l = list()
        for (typed in listOf("my-project.livekit.cloud", "https://FCM.vendorapis.example:443")) {
            val e = assertFailsWith<HfcpException> { HfcpApi.discover(http, ServerAddress.parse(typed)!!, l) }
            assertEquals("transport.third_party", e.code)
            assertTrue(e.isThirdPartyRefusal)
            assertTrue(e.userMessage(typed).contains("third party"), e.userMessage(typed))
        }
        assertEquals(0, sent, "nothing was sent")
        HfcpApi.discover(http, ServerAddress.parse("chat.home.example")!!, l)
        assertEquals(1, sent)
    }

    @Test
    fun `a discovery api on a listed host is refused`() = runTest {
        val http = HttpClient(MockEngine {
            respond("""{"hfcp":"0.1","api":"https://homewren.example-cloud.com/v1"}""", HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, "application/json"))
        }) { configure() }
        val e = assertFailsWith<HfcpException> { HfcpApi.discover(http, ServerAddress.parse("chat.home.example")!!, list()) }
        assertEquals("transport.third_party", e.code)
    }

    @Test
    fun `listed hosts are refused even where the allowlist would let them through`() = runTest {
        val l = list()
        val allow = HostAllowlist(l)
        allow.signedIn("https://chat.home.example/v1")
        assertTrue(allow.allows("https://chat.home.example/v1/sync"))
        assertFalse(allow.allowMedia("wss://my-project.livekit.cloud"), "a media URL on a listed host")
        assertFalse(allow.allows("wss://my-project.livekit.cloud/rtc"))

        // The admin lists the server's own provider after the fact: everything to it stops, with the third-party reason.
        l.setServer(BlockedHosts(hosts = listOf(BlockedHost("home.example", "bigtech", custom = true))))
        assertFalse(allow.allows("https://chat.home.example/v1/sync"))
        val http = HttpClient(MockEngine { respond("{}") }) { configure(allow) }
        val e = assertFailsWith<ThirdPartyHostException> { http.get("https://chat.home.example/v1/me") }
        assertTrue(e.isThirdPartyRefusal)
        assertEquals("bigtech", e.entry.category)
    }

    @Test
    fun `listed ICE servers are dropped, even on an allowed host`() {
        val l = list()
        val allow = HostAllowlist(l)
        allow.signedIn("https://chat.home.example/v1")
        assertTrue(allow.allowMedia("wss://media.home.example:7880"))
        assertTrue(allow.allowsIce("turn:media.home.example:3478?transport=udp"))
        assertFalse(allow.allowsIce("turn:global.turn.twilio.com:3478?transport=udp"))
        assertFalse(allow.allowsIce("stun:stun.l.google.com:19302"))
        l.setServer(BlockedHosts(hosts = listOf(BlockedHost("media.home.example", "rtc", custom = true))))
        assertFalse(allow.allowsIce("turn:media.home.example:3478?transport=udp"), "listed beats allowed")
    }

    @Test
    fun `tunnels and cloud hosts are warned about, not refused`() = runTest {
        val l = list()
        assertNull(l.refusing("laptop.tail1234.ts.net"))
        assertEquals("relay", l.warning("laptop.tail1234.ts.net:8443")?.category)
        assertNull(l.warning("fcm.vendorapis.example"), "a refused host is not merely a warning")

        // Sign-in goes ahead (the app asks the person first) ...
        var sent = 0
        val http = HttpClient(MockEngine {
            sent++
            respond(
                """{"hfcp":"0.1","api":"https://laptop.tail1234.ts.net:8443/v1",
                   "third_party":{"refused":true,"list_version":"test.1","hosts":9,
                     "warnings":[{"about":"proxy","provider":"cloudflare","category":"cloud"},
                                 {"about":"media","host":"media.example.org","provider":"amazonaws.com","category":"cloud","why":"Media on AWS."}]}}""",
                HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, "application/json"),
            )
        }) { configure() }
        val address = ServerAddress.parse("laptop.tail1234.ts.net:8443")!!
        val disc = HfcpApi.discover(http, address, l)
        assertEquals(1, sent)

        // ... and the warnings say who is in the path: the tunnel, and what the server reports about itself.
        val warnings = com.amolven.homewren.core.net.ThirdPartyWarnings.of(address.origin, disc.api, disc, list = l)
        assertEquals(listOf("server", "proxy", "media"), warnings.map { it.about })
        assertEquals("Tailscale", warnings[0].provider)
        assertEquals("ts.net", warnings[0].listed)
        assertEquals("AWS", warnings[2].provider)
        assertEquals("Tunnels: the provider is in the path.", warnings[0].why)
        assertEquals("Cloud infrastructure.", warnings[1].why, "a server's warning without a reason gets the list's")
        assertEquals("Media on AWS.", warnings[2].why)
        assertEquals("Through Tailscale · laptop.tail1234.ts.net",com.amolven.homewren.core.net.ThirdPartyWarnings.line(warnings[0]))

        // The allowlist still allows only the server and its media host, wherever they are.
        val allow = HostAllowlist(l)
        allow.signedIn(address.origin, disc.api)
        assertTrue(allow.allows("wss://laptop.tail1234.ts.net:8443/v1/ws"))
        assertTrue(allow.allowMedia("wss://media-1.eu-west-1.amazonaws.com:7880"))
        assertEquals(listOf("media"), com.amolven.homewren.core.net.ThirdPartyWarnings.of(null, null, null, allow.mediaUrls, l).map { it.about })
        assertFalse(allow.allows("https://other.tail1234.ts.net/"), "a warn host is not a free pass")
        assertTrue(com.amolven.homewren.core.net.ThirdPartyWarnings.of("https://chat.home.example", "https://chat.home.example/v1", null, list = l).isEmpty())
    }

    @Test
    fun `the most specific entry wins, and a server can't soften a built-in refusal`() {
        val l = list()
        l.setServer(BlockedHosts(
            categories = mapOf("cloud" to com.amolven.homewren.core.api.HostCategory("warn", "")),
            hosts = listOf(
                BlockedHost("vendorapis.example", "cloud", custom = true, action = "warn"), // can't soften a built-in
                BlockedHost("evil.amazonaws.com", "telemetry", custom = true, action = "refuse"),
                BlockedHost("tunnels.example", "relay", custom = true), // action from the category
                BlockedHost("storage.vendorapis.example", "cloud", custom = true), // more specific, but only the server's
            ),
        ))
        assertTrue(l.match("storage.vendorapis.example")!!.refuse)
        assertTrue(l.match("bucket.storage.vendorapis.example")!!.refuse)
        assertTrue(l.match("www.vendorapis.example")!!.refuse)
        assertTrue(l.match("x.evil.amazonaws.com")!!.refuse, "a refusing child under a warned-about parent")
        assertFalse(l.match("x.amazonaws.com")!!.refuse)
        assertFalse(l.match("a.tunnels.example")!!.refuse)
    }

    @Test
    fun `an old-style category without an action refuses`() {
        val old = ThirdPartyList { """{"version":"old","categories":{"push":"Vendor push."},"hosts":{"push":["push.apple.com"]}}""" }
        assertTrue(old.match("api.push.apple.com")!!.refuse)
        assertEquals("Vendor push.", old.why("push"))
        val fromServer = com.amolven.homewren.core.api.Hfcp.json.decodeFromString(
            BlockedHosts.serializer(),
            """{"version":"v","categories":{"push":"Vendor push.","relay":{"action":"warn","why":"Tunnels."}},
               "hosts":[{"host":"tunnels.example","category":"relay","action":"warn","custom":true}]}""",
        )
        assertEquals("refuse", fromServer.categories["push"]?.action)
        assertEquals("warn", fromServer.categories["relay"]?.action)
        assertFalse(fromServer.hosts.single().refuse)
    }

    @Test
    fun `the server's transport refusals reach the app as a blocking refusal`() = runTest {
        var refused: HfcpException? = null
        var signedOut = 0
        val http = HttpClient(MockEngine {
            respond(
                """{"error":{"code":"transport.third_party","message":"A third-party proxy is in front of this server."}}""",
                HttpStatusCode.Forbidden, headersOf(HttpHeaders.ContentType, "application/json"),
            )
        }) { configure() }
        val api = HfcpApi(http, "https://chat.home.example/v1", "tok", onRefused = { refused = it }) { signedOut++ }
        val e = assertFailsWith<HfcpException> { api.me() }
        assertTrue(e.isThirdPartyRefusal)
        assertEquals("transport.third_party", refused?.code)
        assertEquals("A third-party proxy is in front of this server.", e.userMessage("chat.home.example"))
        assertEquals(0, signedOut, "refused is not signed out")
    }

    @Test
    fun `ending a session keeps a sign-in that has started since`() {
        val allow = HostAllowlist(list())
        allow.signedIn("https://chat.home.example/v1")
        allow.endSession()
        assertFalse(allow.allows("https://chat.home.example/v1/me"))
        allow.signedIn("https://chat.home.example/v1")
        allow.beforeSignIn("https://other.home.example")
        allow.endSession()
        assertTrue(allow.allows("https://other.home.example/.well-known/hfcp"))
    }

    @Test
    fun `the server's list is kept in the cache`() {
        val list = BlockedHosts("v.2", hosts = listOf(BlockedHost("home-isp.example", "relay", custom = true)))
        ThirdPartyList.app.setServer(list)
        val r = Recorded.load()
        val (store, _) = recordedStore(r)
        val head = Cache.head(store)!!
        val text = Cache.encodeHead(head)
        ThirdPartyList.app.setServer(null)
        assertNull(ThirdPartyList.app.match("relay.home-isp.example"))
        Cache.restore(store, Cache.decodeHead(text)!!, emptyList())
        assertNotNull(ThirdPartyList.app.match("relay.home-isp.example"))
    }
}
