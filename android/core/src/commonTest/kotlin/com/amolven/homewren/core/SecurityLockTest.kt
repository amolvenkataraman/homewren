package com.amolven.homewren.core

import com.amolven.homewren.core.api.CallsInfo
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.ThirdPartyInfo
import com.amolven.homewren.core.api.ThirdPartyWarning
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.core.net.Providers
import com.amolven.homewren.core.net.SecurityLock
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.homewren.core.net.ThirdPartyWarnings
import kotlin.test.Test
import com.amolven.homewren.core.net.TlsBinding
import com.amolven.homewren.core.net.TlsCheck
import com.amolven.homewren.core.net.TlsPin
import com.amolven.homewren.core.net.TlsResult
import com.amolven.homewren.core.net.TlsSeen
import com.amolven.homewren.core.net.TlsStatement
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** The security lock's state (spec §5.4): green, amber or red, and what its sheet lists. */
class SecurityLockTest {
    private val list = ThirdPartyList {
        """
        { "version": "lock.1",
          "categories": { "rtc": {"action": "refuse", "why": "Hosted media."},
                          "bigtech": {"action": "refuse", "why": "Big tech."},
                          "relay": {"action": "warn", "level": "middleman", "why": "Tunnels: the provider is in the path."},
                          "relay-decrypting": {"action": "warn", "level": "compromised", "why": "Tunnels that decrypt."},
                          "cloud": {"action": "warn", "level": "middleman", "why": "Cloud infrastructure."},
                          "cloud-decrypting": {"action": "warn", "level": "compromised", "why": "CDNs that decrypt."} },
          "hosts": { "rtc": ["livekit.cloud"], "bigtech": ["google.com"],
                     "relay": ["ts.net"], "relay-decrypting": ["trycloudflare.com", "ngrok.app"],
                     "cloud": ["amazonaws.com"], "cloud-decrypting": ["cloudfront.net"] } }
        """
    }

    private val home = "https://chat.home.example"
    private val api = "https://chat.home.example/v1"
    private fun disc(media: String? = "wss://media.home.example", warnings: List<ThirdPartyWarning> = emptyList(), insecure: Boolean = false) =
        Discovery(hfcp = "0.1", api = api, insecure = insecure, calls = media?.let { CallsInfo(mediaUrl = it) }, thirdParty = ThirdPartyInfo(true, "lock.1", 8, warnings))

    @Test
    fun `green - own server and media server over TLS, nothing else`() {
        val r = SecurityLock.of(home, api, disc(), list = list)
        assertEquals(LockState.Secure, r.state)
        assertEquals(listOf("server" to "chat.home.example", "media" to "media.home.example"), r.parties.map { it.role to it.host })
        assertTrue(r.parties.all { it.encrypted && !it.userCa })
        assertTrue(r.warnings.isEmpty() && r.problems.isEmpty())
    }

    @Test
    fun `amber - a warned server, API or media host`() {
        val ts = SecurityLock.of("https://laptop.tail1234.ts.net:8443", "https://laptop.tail1234.ts.net:8443/v1", disc(media = "wss://laptop.tail1234.ts.net:7443"), list = list)
        assertEquals(LockState.ThirdParty, ts.state)
        assertEquals(listOf("server", "media"), ts.warnings.map { it.about }, "one per (about, host)")
        assertEquals("Tailscale", ts.warnings[0].provider)
        assertEquals("ts.net", ts.warnings[0].listed)
        assertEquals("Through Tailscale · laptop.tail1234.ts.net", ThirdPartyWarnings.line(ts.warnings[0]))

        val media = SecurityLock.of(home, api, disc(media = null), mediaUrls = listOf("wss://lk.eu-west-1.amazonaws.com"), list = list)
        assertEquals(LockState.ThirdParty, media.state)
        assertEquals("Calls through AWS · lk.eu-west-1.amazonaws.com", ThirdPartyWarnings.line(media.warnings.single()))
    }

    @Test
    fun `amber - the server's own discovery warnings, deduplicated against the app's`() {
        val push = ThirdPartyWarning(about = "push", host = "ntfy.eu-west-1.amazonaws.com", listed = "amazonaws.com", category = "cloud", level = "middleman", why = "")
        val r = SecurityLock.of(home, api, disc(warnings = listOf(push)), list = list)
        assertEquals(LockState.ThirdParty, r.state)
        assertEquals("AWS", r.warnings.single().provider)
        assertEquals("Cloud infrastructure.", r.warnings.single().why, "the list's reason when the server gives none")
        assertEquals("Notifications through AWS · ntfy.eu-west-1.amazonaws.com", ThirdPartyWarnings.line(r.warnings.single()))

        // The server reports the media host the app also finds itself: one warning, not two.
        val sameMedia = ThirdPartyWarning(about = "media", host = "lk.eu-west-1.amazonaws.com", listed = "amazonaws.com", category = "cloud", why = "Media on AWS.")
        val both = SecurityLock.of(home, api, disc(media = "wss://lk.eu-west-1.amazonaws.com", warnings = listOf(sameMedia)), list = list)
        assertEquals(1, both.warnings.size)
        assertEquals("AWS", both.warnings.single().provider)
    }

    @Test
    fun `amber - a certificate from a CA installed on the phone`() {
        val r = SecurityLock.of(home, api, disc(), userCaHosts = setOf("chat.home.example"), list = list)
        assertEquals(LockState.ThirdParty, r.state)
        assertTrue(r.parties.first { it.role == "server" }.userCa)
        assertTrue(r.warnings.isEmpty())
    }

    @Test
    fun `red - plain http, plain ws media, or a server in test mode`() {
        val http = SecurityLock.of("http://192.168.0.42:8080", "http://192.168.0.42:8080/v1", disc(media = "ws://192.168.0.42:7880"), list = list)
        assertEquals(LockState.NotSecure, http.state)
        assertFalse(http.parties.any { it.encrypted })
        assertEquals(2, http.problems.size)
        assertEquals("192.168.0.42", http.unencryptedHost)
        assertEquals(null, http.refusedHost)

        val wsMedia = SecurityLock.of(home, api, disc(media = "ws://media.home.example:7880"), list = list)
        assertEquals(LockState.NotSecure, wsMedia.state)

        val testMode = SecurityLock.of(home, api, disc(insecure = true), list = list)
        assertEquals(LockState.NotSecure, testMode.state)
    }

    @Test
    fun `red beats amber - a refused third party or a refusal on screen`() {
        val refusedMedia = SecurityLock.of("https://laptop.tail1234.ts.net", null, disc(media = "wss://my-project.livekit.cloud"), list = list)
        assertEquals(LockState.NotSecure, refusedMedia.state)
        assertTrue(refusedMedia.problems.single().contains("LiveKit Cloud"), refusedMedia.problems.single())
        assertEquals("my-project.livekit.cloud", refusedMedia.refusedHost)
        assertEquals(null, refusedMedia.unencryptedHost)

        val refusal = SecurityLock.of(home, api, disc(), refusal = "The server refused: a third party is in the path.", list = list)
        assertEquals(LockState.NotSecure, refusal.state)
        assertEquals("chat.home.example", refusal.refusedHost)

        val insecure = SecurityLock.of(home, api, disc(), refusal = "transport.insecure", refusalThirdParty = false, list = list)
        assertEquals(LockState.NotSecure, insecure.state)
        assertEquals(null, insecure.refusedHost)
        assertEquals("chat.home.example", insecure.unencryptedHost)
    }

    @Test
    fun `the media servers a call named come from the allowlist`() {
        val allow = HostAllowlist(list)
        allow.signedIn(home, api)
        val before = allow.changes.value
        assertTrue(allow.allowMedia("wss://media.home.example:7880/rtc?access_token=x"))
        assertTrue(allow.changes.value > before)
        assertEquals(setOf("wss://media.home.example:7880"), allow.mediaUrls, "scheme, host and port only")
        val r = SecurityLock.of(home, api, disc(media = null), mediaUrls = allow.mediaUrls, list = list)
        assertEquals(LockState.Secure, r.state)
        assertEquals("media.home.example", r.parties.last().host)
    }

    @Test
    fun `provider names`() {
        assertEquals("Tailscale", Providers.name("laptop.tail1234.ts.net"))
        assertEquals("Cloudflare", Providers.name("x.trycloudflare.com"))
        assertEquals("AWS", Providers.name("amazonaws.com"))
        assertEquals("AWS CloudFront", Providers.name("cloudfront"))
        assertEquals("Microsoft Azure Front Door", Providers.name("Azure Front Door"))
        assertEquals("unknown.example", Providers.name("unknown.example"))
    }

    @Test
    fun `calls v2 - the server itself carries calls, encrypted, and nothing else is named`() {
        val d = Discovery(hfcp = "0.1", api = api, profiles = listOf("core", "calls"), calls = CallsInfo(v = 2, udp = 7882, tcp = 7881), thirdParty = ThirdPartyInfo(true, "lock.1", 8, emptyList()))
        val r = SecurityLock.of(home, api, d, list = list)
        assertEquals(LockState.Secure, r.state)
        assertEquals(listOf("server" to "chat.home.example", "media" to "chat.home.example"), r.parties.map { it.role to it.host })
        assertTrue(r.parties.all { it.encrypted })
        val off = SecurityLock.of(home, api, d.copy(profiles = listOf("core")), list = list)
        assertEquals(listOf("server"), off.parties.map { it.role }, "no calls, no calls row")
    }

    @Test
    fun `discovery's calls field and a warning's listed entry decode`() {
        val d = Hfcp.json.decodeFromString(
            Discovery.serializer(),
            """{"hfcp":"0.1","api":"$api","calls":{"media_url":"wss://media.home.example"},
               "third_party":{"refused":true,"warnings":[{"about":"server","host":"laptop.tail1234.ts.net","listed":"ts.net","category":"relay","why":"Tunnel."}]}}""",
        )
        assertEquals("wss://media.home.example", d.calls?.mediaUrl)
        assertEquals("ts.net", d.thirdParty!!.warnings.single().listed)
        val r = SecurityLock.of("https://laptop.tail1234.ts.net", api, d, list = list)
        assertEquals(1, r.warnings.size, "the server's warning and the app's own check of the address are one")
    }

    @Test
    fun `red - a provider that decrypts, though allowed`() {
        // A Cloudflare Tunnel address: TLS ends at Cloudflare.
        val tunnel = SecurityLock.of("https://abc-def.trycloudflare.com", "https://abc-def.trycloudflare.com/v1", disc(media = null), list = list)
        assertEquals(LockState.NotSecure, tunnel.state)
        assertEquals(null, tunnel.refusedHost, "allowed: not a refusal")
        assertEquals(null, tunnel.unencryptedHost)
        assertEquals("Cloudflare", tunnel.decrypting.single().provider)
        assertEquals("Readable by Cloudflare · abc-def.trycloudflare.com", ThirdPartyWarnings.line(tunnel.decrypting.single()))

        // A proxy the server detected from its headers: red even from an older server that sends no level.
        val proxy = ThirdPartyWarning(about = "proxy", provider = "cloudflare", category = "cloud", detected = listOf("Cf-Ray"))
        val r = SecurityLock.of(home, api, disc(warnings = listOf(proxy)), list = list)
        assertEquals(LockState.NotSecure, r.state)
        assertEquals(listOf("Cf-Ray"), r.decrypting.single().detected)

        // A rewritten discovery can't soften a category the app knows decrypts.
        val softened = ThirdPartyWarning(about = "server", host = "x.cloudfront.net", category = "cloud-decrypting", level = "middleman")
        assertEquals(LockState.NotSecure, SecurityLock.of(home, api, disc(warnings = listOf(softened)), list = list).state)
        // An unknown category with no level fails closed; with the server's middleman it stays amber.
        assertEquals(LockState.NotSecure, SecurityLock.of(home, api, disc(warnings = listOf(ThirdPartyWarning(about = "server", host = "v.example", category = "newkind"))), list = list).state)
        assertEquals(LockState.ThirdParty, SecurityLock.of(home, api, disc(warnings = listOf(ThirdPartyWarning(about = "server", host = "v.example", category = "newkind", level = "middleman"))), list = list).state)

        // Red beats amber: Tailscale and Cloudflare together.
        val both = SecurityLock.of("https://laptop.tail1234.ts.net", null, disc(media = "wss://media.x.cloudfront.net"), list = list)
        assertEquals(LockState.NotSecure, both.state)
        assertEquals(listOf("media"), both.decrypting.map { it.about })
    }

    private val now = 1_765_700_000L
    private val st = TlsStatement(key = "ed25519:K", fingerprint = "9141:6864", host = "chat.home.example", tls = "server", binding = "B", time = now, sig = "S")
    private val ok = { _: String, _: String, _: String -> true }
    private fun seen(binding: String? = null, spki: String? = null, tls: String? = "TLSv1.3", host: String = "chat.home.example", at: Long = now) =
        TlsSeen(host, tls, binding, spki, at)

    @Test
    fun `the phone's TLS check - terminated or a changed key is red`() {
        val pin = TlsPin("ed25519:K", "9141:6864")
        assertEquals(TlsCheck.EndToEnd, TlsBinding.check(st, pin, ok, seen("B")).check)
        assertEquals(TlsCheck.Terminated, TlsBinding.check(st, pin, ok, seen("other")).check)
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(st, pin, ok, seen()).check, "Android 9 and older can't read the binding")
        assertEquals(TlsCheck.KeyChanged, TlsBinding.check(st.copy(key = "ed25519:Proxy"), pin, ok, seen("B")).check)
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(st, null, ok, seen("B")).check)
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(null, pin, ok, seen("B")).check, "a blocked check leaves the phone unchecked")
        val proxy = st.copy(tls = "proxy", binding = null, spki = listOf("sha256/caddy="))
        assertEquals(TlsCheck.ProxyPin, TlsBinding.check(proxy, pin, ok, seen(spki = "sha256/caddy=", host = "Chat.Home.Example:443")).check)
        assertEquals(TlsCheck.Terminated, TlsBinding.check(proxy, pin, ok, seen(spki = "sha256/cdn=")).check)
        assertEquals("HFCP-TLS-v1\nchat.home.example\nproxy\n-\nsha256/caddy=\n$now", proxy.signedText())

        val terminated = SecurityLock.of(home, api, disc(), list = list, tls = TlsBinding.check(st, pin, ok, seen("other")))
        assertEquals(LockState.NotSecure, terminated.state)
        assertTrue(terminated.tlsBroken)
        assertTrue(terminated.problems.single().startsWith("TLS ends before chat.home.example"))
    }

    @Test
    fun `the phone's TLS check - a blocked statement is amber, never green`() {
        val pin = TlsPin("ed25519:K", "9141:6864")
        val blocked = TlsResult(TlsCheck.Unchecked, pin, pin.fingerprint, blocked = true)
        val r = SecurityLock.of(home, api, disc(), list = list, tls = blocked)
        assertEquals(LockState.ThirdParty, r.state, "a blocked /tls-binding must not leave the lock green")
        assertTrue(r.tlsBlocked)
        assertTrue(r.problems.isEmpty())
        // An unchecked result that wasn't blocked (no exporter on this socket) leaves the list to decide.
        assertEquals(LockState.Secure, SecurityLock.of(home, api, disc(), list = list, tls = TlsResult(TlsCheck.Unchecked, pin)).state)
    }

    @Test
    fun `the phone's TLS check - only a verified key lowers a listed decrypting host to amber`() {
        val ngrokTls = "https://hfcp-house.ngrok.app"
        val tofu = TlsBinding.check(st, TlsPin("ed25519:K"), ok, seen("B"))
        assertEquals(LockState.NotSecure, SecurityLock.of(ngrokTls, "$ngrokTls/v1", disc(media = null), list = list, tls = tofu).state, "a first-use pin never vouches")
        val verified = TlsBinding.check(st, TlsPin("ed25519:K", verified = true), ok, seen("B"))
        assertTrue(verified.vouches)
        val r = SecurityLock.of(ngrokTls, "$ngrokTls/v1", disc(media = null), list = list, tls = verified)
        assertEquals(LockState.ThirdParty, r.state, "ngrok passes TLS through to the server: it sees who and when")
        assertTrue(r.warnings.single().why.startsWith("This $thisDevice checked"))
    }

    /** SEC2 M10: with a pinned key, nothing done to the statement in between leaves the phone unchecked. */
    @Test
    fun `TestSEC2 the phone's TLS check fails closed`() {
        val pin = TlsPin("ed25519:K", "9141:6864")
        val red = mapOf(
            "a stripped signature" to TlsBinding.check(st.copy(sig = ""), pin, ok, seen("B")),
            "a broken signature" to TlsBinding.check(st, pin, { _, _, _ -> false }, seen("B")),
            "TLS 1.2 where the server ends TLS" to TlsBinding.check(st, pin, ok, seen(tls = "TLSv1.2")),
            "a statement for another host" to TlsBinding.check(st.copy(host = "evil.example"), pin, ok, seen("B")),
            "an old statement" to TlsBinding.check(st, pin, ok, seen("of this connection", at = now + 3600)),
            "an old statement, the binding unreadable" to TlsBinding.check(st, pin, ok, seen(at = now + 3600)),
            "an old proxy statement" to
                TlsBinding.check(st.copy(tls = "proxy", binding = null, spki = listOf("sha256/caddy=")), pin, ok, seen(spki = "sha256/caddy=", at = now + 3600)),
            "a replayed none over TLS" to TlsBinding.check(st.copy(tls = "none", binding = null), pin, ok, seen()),
            "server without a binding" to TlsBinding.check(st.copy(binding = null), pin, ok, seen("B")),
            "a proxy statement without pins" to TlsBinding.check(st.copy(tls = "proxy", binding = null), pin, ok, seen(spki = "sha256/caddy=")),
            "a proxy statement with an empty pin" to TlsBinding.check(st.copy(tls = "proxy", binding = null, spki = listOf("")), pin, ok, seen(spki = "")),
            "an unknown mode" to TlsBinding.check(st.copy(tls = "elsewhere"), pin, ok, seen("B")),
        )
        for ((what, r) in red) assertEquals(TlsCheck.Terminated, r.check, what)
        val terminated = SecurityLock.of(home, api, disc(), list = list, tls = red.getValue("a stripped signature"))
        assertEquals(LockState.NotSecure, terminated.state)
        // Test mode over plain HTTP stays unchecked; a small clock skew is fine.
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(st.copy(tls = "none", binding = null), pin, ok, seen(tls = null)).check)
        assertEquals(TlsCheck.EndToEnd, TlsBinding.check(st, pin, ok, seen("B", at = now - 120)).check)
    }
}
