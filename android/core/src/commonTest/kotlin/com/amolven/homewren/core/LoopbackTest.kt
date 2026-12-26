package com.amolven.homewren.core

import com.amolven.homewren.core.api.CallsInfo
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.api.ThirdPartyInfo
import com.amolven.homewren.core.api.ThirdPartyWarning
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.net.ConvLock
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.core.net.Loopback
import com.amolven.homewren.core.net.SecurityLock
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.homewren.core.net.TlsBinding
import com.amolven.homewren.core.net.TlsCheck
import com.amolven.homewren.core.net.TlsPin
import com.amolven.homewren.core.net.TlsResult
import com.amolven.homewren.core.net.TlsSeen
import com.amolven.homewren.core.net.TlsStatement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Spec §5.4's loopback test-mode display exception: which hosts are loopback, and what the lock then shows. */
class LoopbackTest {
    private val list = ThirdPartyList {
        """
        { "version": "loop.1",
          "categories": { "rtc": {"action": "refuse", "why": "Hosted media."},
                          "relay": {"action": "warn", "level": "middleman", "why": "Tunnels."},
                          "relay-decrypting": {"action": "warn", "level": "compromised", "why": "Tunnels that decrypt."} },
          "hosts": { "rtc": ["livekit.cloud"], "relay": ["ts.net"], "relay-decrypting": ["trycloudflare.com"] } }
        """
    }

    @Test
    fun `loopback hosts - exactly localhost, 127 slash 8 and the IPv6 one`() {
        for (h in listOf("localhost", "LOCALHOST", "127.0.0.1", "127.0.0.2", "127.255.255.254", "127.1.2.3", "::1", "[::1]", "0:0:0:0:0:0:0:1", "::0:1")) {
            assertTrue(Loopback.isHost(h), h)
        }
        for (h in listOf(
            "", "0.0.0.0", "::", "::2", "1::1", "::ffff:127.0.0.1", "::1%lo", "128.0.0.1", "126.255.255.255", "127.0.0.256",
            "127.1", "0177.0.0.1", "127.000.000.001", "0x7f.0.0.1", "192.168.0.42", "10.0.0.1",
            "localhost.evil.com", "evil-localhost", "mylocalhost", "localhost.", "foo.localhost", "127.0.0.1.nip.io", "127.0.0.1.evil.com",
        )) {
            assertFalse(Loopback.isHost(h), h)
        }
    }

    @Test
    fun `loopback URLs - parsed first, so names and userinfo can't pass for loopback`() {
        for (u in listOf("http://localhost:8080", "http://localhost", "http://127.0.0.1:8080/v1", "http://[::1]:8080", "https://localhost:8443", "ws://127.0.0.1:7881/ws")) {
            assertTrue(Loopback.isUrl(u), u)
        }
        for (u in listOf(
            "http://localhost.evil.com", "http://localhost.evil.com:8080", "http://127.0.0.1.nip.io:8080", "http://0.0.0.0:8080",
            "http://user@localhost@evil", "http://localhost@evil.com", "http://localhost:8080@evil.com", "http://alice@localhost:8080",
            "http://192.168.0.42:8080", "localhost:8080", "http://", "", null, "http://local host",
        )) {
            assertFalse(Loopback.isUrl(u), u.toString())
        }
        // What someone types on the sign-in screen goes through the same parser.
        assertTrue(Loopback.isUrl(ServerAddress.parse("http://localhost:8080")!!.origin))
        assertTrue(Loopback.isUrl(ServerAddress.parse("http://[::1]:8080")!!.origin))
        assertFalse(Loopback.isUrl(ServerAddress.parse("localhost.evil.com")!!.origin))
    }

    private fun disc(api: String, insecure: Boolean = true, warnings: List<ThirdPartyWarning> = emptyList()) = Discovery(
        hfcp = "0.1", api = api, insecure = insecure, profiles = listOf("core", "calls"), calls = CallsInfo(v = 2, tcp = 7881),
        thirdParty = ThirdPartyInfo(true, "loop.1", 3, warnings),
    )

    @Test
    fun `a test-mode server at a loopback address is green, with no test-mode red`() {
        for (origin in listOf("http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080")) {
            val r = SecurityLock.of(origin, "$origin/v1", disc("$origin/v1"), list = list)
            assertEquals(LockState.Secure, r.state, origin)
            assertTrue(r.testModeWaived, origin)
            assertTrue(r.problems.isEmpty(), r.problems.toString())
            assertEquals(null, r.unencryptedHost)
            assertTrue(r.parties.all { it.loopback && it.secure && !it.encrypted }, r.parties.toString())
            assertEquals(listOf("server", "media"), r.parties.map { it.role })
            assertEquals(LockState.Secure, r.state)
            // The conversation levels apply as before: green imposes nothing.
            assertEquals(ConvLevel.Local, ConvLevel.of(r.state))
        }
        assertTrue(Loopback.testModeWaived("http://localhost:8080", disc("/v1"), api = "/v1"), "a relative api lives on the origin")
    }

    @Test
    fun `everything else keeps the test-mode red`() {
        // A LAN address: plain http, red, as today.
        val lan = SecurityLock.of("http://192.168.0.42:8080", "http://192.168.0.42:8080/v1", disc("http://192.168.0.42:8080/v1"), list = list)
        assertEquals(LockState.NotSecure, lan.state)
        assertFalse(lan.testModeWaived)
        assertEquals("192.168.0.42", lan.unencryptedHost)
        // Names that only look like loopback, and the unspecified address.
        for (origin in listOf("http://localhost.evil.com:8080", "http://127.0.0.1.nip.io:8080", "http://0.0.0.0:8080")) {
            val r = SecurityLock.of(origin, "$origin/v1", disc("$origin/v1"), list = list)
            assertEquals(LockState.NotSecure, r.state, origin)
            assertFalse(r.testModeWaived, origin)
        }
        // Loopback, but the server doesn't announce test mode: no exception.
        val quiet = SecurityLock.of("http://localhost:8080", "http://localhost:8080/v1", disc("http://localhost:8080/v1", insecure = false), list = list)
        assertEquals(LockState.NotSecure, quiet.state)
        assertFalse(quiet.testModeWaived)
        // Loopback origin, but discovery sends the API to the LAN in plain http: that leaves the device.
        val leaks = SecurityLock.of("http://localhost:8080", "http://192.168.0.42:8080/v1", disc("http://192.168.0.42:8080/v1"), list = list)
        assertEquals(LockState.NotSecure, leaks.state)
        assertFalse(leaks.testModeWaived)
        // A plain-http media server elsewhere still counts, even when the server itself is on loopback.
        val media = SecurityLock.of("http://localhost:8080", "http://localhost:8080/v1", disc("http://localhost:8080/v1"), mediaUrls = listOf("ws://192.168.0.42:7880"), list = list)
        assertEquals(LockState.NotSecure, media.state)
        assertEquals("192.168.0.42", media.unencryptedHost)
        assertTrue(media.testModeWaived)
    }

    @Test
    fun `other reasons the lock drops still apply on loopback`() {
        val o = "http://localhost:8080"
        // A refusal on screen.
        val refused = SecurityLock.of(o, "$o/v1", disc("$o/v1"), refusal = "The server refused: a third party is in the path.", list = list)
        assertEquals(LockState.NotSecure, refused.state)
        assertEquals("localhost", refused.refusedHost)
        // A refused media host.
        val rtc = SecurityLock.of(o, "$o/v1", disc("$o/v1"), mediaUrls = listOf("wss://x.livekit.cloud"), list = list)
        assertEquals(LockState.NotSecure, rtc.state)
        assertEquals("x.livekit.cloud", rtc.refusedHost)
        // Providers the server reports in its path: amber, and red when they decrypt.
        val ts = ThirdPartyWarning(about = "proxy", host = "laptop.tail1.ts.net", category = "relay", level = "middleman")
        val cf = ThirdPartyWarning(about = "proxy", host = "x.trycloudflare.com", category = "relay-decrypting", level = "compromised")
        assertEquals(LockState.ThirdParty, SecurityLock.of(o, "$o/v1", disc("$o/v1", warnings = listOf(ts)), list = list).state)
        assertEquals(LockState.NotSecure, SecurityLock.of(o, "$o/v1", disc("$o/v1", warnings = listOf(cf)), list = list).state)
        // Conversation levels: the account adds nothing, the conversation's own level stands.
        fun conv(level: String) = Hfcp.json.decodeFromString(
            Conversation.serializer(),
            """{"id":"c_1","type":"group","federation":"on","members":[],"security":{"level":"$level","parties":[]}}""",
        )
        val green = SecurityLock.of(o, "$o/v1", disc("$o/v1"), list = list).state
        for (level in ConvLevel.entries) assertEquals(level, ConvLock.effective(conv(level.wire), green), level.wire)
    }

    private val now = 1_765_700_000L
    private val pin = TlsPin("ed25519:K", "9141:6864")
    private val none = TlsStatement(key = "ed25519:K", fingerprint = "9141:6864", host = "localhost:8080", tls = "none", time = now, sig = "S")
    private val ok = { _: String, _: String, _: String -> true }

    @Test
    fun `the TLS check doesn't fail or go red for a test-mode server on loopback`() {
        val plain = TlsSeen("localhost:8080", null, null, null, now)
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(none, pin, ok, plain).check)
        // Nothing to check over loopback http: a stale clock, an unverifiable signature or another key don't matter.
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(none.copy(time = now - 86_400), pin, ok, plain).check)
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(none, pin, { _, _, _ -> false }, plain).check)
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(none.copy(key = "ed25519:Other"), pin, ok, plain).check)
        assertEquals(TlsCheck.Unchecked, TlsBinding.check(none.copy(host = "[::1]:8080"), pin, ok, TlsSeen("[::1]:8080", null, null, null, now)).check)
        // Not loopback: as before, a broken statement is red.
        val lan = TlsSeen("192.168.0.42:8080", null, null, null, now)
        assertEquals(TlsCheck.Terminated, TlsBinding.check(none.copy(host = "192.168.0.42:8080", time = now - 86_400), pin, ok, lan).check)
        assertEquals(TlsCheck.KeyChanged, TlsBinding.check(none.copy(host = "192.168.0.42:8080", key = "ed25519:Other"), pin, ok, lan).check)
        // A look-alike name gets no exception.
        val evil = TlsSeen("localhost.evil.com:8080", null, null, null, now)
        assertEquals(TlsCheck.Terminated, TlsBinding.check(none.copy(host = "localhost.evil.com:8080", time = now - 86_400), pin, ok, evil).check)
        // Loopback over TLS is checked as usual.
        val tls = TlsSeen("localhost:8443", "TLSv1.3", "other", null, now)
        assertEquals(TlsCheck.Terminated, TlsBinding.check(none.copy(host = "localhost:8443", tls = "server", binding = "B"), pin, ok, tls).check)

        // And in the lock: whatever the check said, loopback test mode stays green.
        val o = "http://localhost:8080"
        for (c in listOf(TlsCheck.Terminated, TlsCheck.KeyChanged)) {
            val r = SecurityLock.of(o, "$o/v1", disc("$o/v1"), list = list, tls = TlsResult(c, pin))
            assertEquals(LockState.Secure, r.state, c.name)
            assertFalse(r.tlsBroken)
        }
        val lanLock = SecurityLock.of("https://chat.home.example", "https://chat.home.example/v1", disc("https://chat.home.example/v1", insecure = false), list = list, tls = TlsResult(TlsCheck.Terminated, pin))
        assertEquals(LockState.NotSecure, lanLock.state)
        assertTrue(lanLock.tlsBroken)
    }
}
