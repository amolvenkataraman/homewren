package com.amolven.homewren.core

import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.HostCategory
import com.amolven.homewren.core.net.AddressList
import com.amolven.homewren.core.net.LocalRoute
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.core.net.PairingCode
import com.amolven.homewren.core.net.Routes
import com.amolven.homewren.core.net.SecurityLock
import com.amolven.homewren.core.net.ThirdPartyWarnings
import com.amolven.homewren.core.net.TlsCheck
import com.amolven.homewren.core.net.TlsPin
import com.amolven.homewren.core.net.TlsResult
import com.amolven.homewren.core.net.TlsSeen
import com.amolven.homewren.core.net.TlsStatement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Local access (spec §4.1): which addresses are kept, when one counts as this server, and what the lock shows there. */
class RoutesTest {
    private val pin = TlsPin("ed25519:home", "3f1a:0000")
    private val origin = "https://chat.home.example"
    private val lan = LocalRoute("pinned", "https://192.168.1.10:8443", spki = listOf("sha256/lan"))
    private val viaName = LocalRoute("public_cert", origin, connect = "192.168.1.10:443")

    private fun usable(vararg r: LocalRoute, key: String = pin.key) = Routes.usable(AddressList(key, addresses = r.toList()), pin, origin)

    @Test
    fun addresses_are_kept_only_from_this_server_and_only_in_a_checkable_form() {
        assertEquals(listOf(lan, viaName), usable(lan, viaName))
        assertTrue(usable(lan, key = "ed25519:other").isEmpty())
        assertTrue(Routes.usable(AddressList(pin.key, addresses = listOf(lan)), null, origin).isEmpty())
        assertTrue(
            usable(
                lan.copy(url = "http://192.168.1.10:8443"), lan.copy(spki = emptyList()), lan.copy(url = "https://192.168.1.10:8443/x"),
                viaName.copy(url = "https://evil.example"), viaName.copy(connect = "evil.example:443"), viaName.copy(connect = "192.168.1.10:444"),
                viaName.copy(connect = null), lan.copy(kind = "trust_me"),
            ).isEmpty(),
        )
    }

    private fun statement(tls: String = "server", spki: List<String> = listOf("sha256/lan"), binding: String? = "b", key: String = pin.key, host: String = "192.168.1.10") =
        TlsStatement(key = key, host = host, tls = tls, binding = binding, spki = spki, time = 1000, sig = "s")

    private fun seen(binding: String? = "b", spki: String? = "sha256/lan", tls: String? = "TLSv1.3", host: String = "192.168.1.10:8443") = TlsSeen(host, tls, binding, spki, 1000)

    private fun check(st: TlsStatement?, seen: TlsSeen = seen(), route: LocalRoute = lan, signed: Boolean = true) = Routes.check(route, st, pin, { _, _, _ -> signed }, seen)?.check

    @Test
    fun only_this_server_counts_at_a_pinned_address() {
        assertEquals(TlsCheck.EndToEnd, check(statement()))
        // Android 10 and 11 can't read the binding: the signed certificate key is proof enough.
        assertEquals(TlsCheck.EndToEnd, check(statement(), seen(binding = null)))
        assertNull(check(null), "no statement")
        assertNull(check(statement(key = "ed25519:other")), "someone else's server")
        assertNull(check(statement(), signed = false), "forged")
        assertNull(check(statement(binding = "x")), "relayed through another TLS session")
        assertNull(check(statement(spki = listOf("sha256/other")), seen(binding = null)), "relayed by a device with its own certificate")
        assertNull(check(statement(), seen(spki = "sha256/evil", binding = null)), "wrong certificate")
        assertNull(check(statement(tls = "proxy")), "not the server's own listener")
        assertNull(check(statement(host = "192.168.1.99")), "for another address")
        assertNull(check(statement(), seen(tls = "TLSv1.2")))
    }

    @Test
    fun a_wrong_server_clock_does_not_matter_when_something_better_shows_it_is_now() {
        val old = statement().copy(time = 5)
        assertEquals(TlsCheck.EndToEnd, check(old), "this connection's binding")
        assertEquals(TlsCheck.EndToEnd, check(old, seen(binding = null)), "the pinned certificate")
        assertNull(check(old, seen(binding = "x")), "another connection's")
        fun first(st: TlsStatement, seen: TlsSeen) = Routes.check(lan, st, pin, { _, _, _ -> true }, seen, known = false)?.check
        assertNull(first(old, seen(binding = null)), "a certificate nobody knew, and an old statement")
        val asked = seen(binding = null).copy(nonce = "n1")
        assertEquals(TlsCheck.EndToEnd, first(old.copy(nonce = "n1", nonceSig = "s"), asked))
        assertNull(first(old.copy(nonce = "n2", nonceSig = "s"), asked), "an answer to someone else")
        assertNull(first(old.copy(nonce = "n1"), asked), "not signed")
        assertEquals("HFCP-TLS-v2\n192.168.1.10\nserver\nb\nsha256/lan\n5\nn1", old.copy(nonce = "n1").nonceText()) // as the server's tlsbind
        // At the public address, too: the operator's proxy, and the nonce.
        val proxy = statement(tls = "proxy", spki = listOf("sha256/le"), binding = null, host = "chat.home.example").copy(time = 5)
        val at = seen(spki = "sha256/le", host = "chat.home.example").copy(nonce = "n1")
        assertNull(check(proxy, at, viaName))
        assertEquals(TlsCheck.ProxyPin, check(proxy.copy(nonce = "n1", nonceSig = "s"), at, viaName))
    }

    @Test
    fun the_public_certificate_at_home_is_checked_against_the_key_too() {
        val st = statement(tls = "proxy", spki = listOf("sha256/le"), binding = null, host = "chat.home.example")
        val at = seen(spki = "sha256/le", host = "chat.home.example")
        assertEquals(TlsCheck.ProxyPin, check(st, at, viaName))
        assertNull(check(st.copy(key = "ed25519:other"), at, viaName))
        assertNull(check(st, at.copy(spki = "sha256/other"), viaName))
        assertNull(check(null, at, viaName))
    }

    @Test
    fun file_urls_move_with_the_address() {
        val file = "https://chat.home.example/v1/f/abc?sig=1&exp=2"
        assertEquals("https://192.168.1.10:8443/v1/f/abc?sig=1&exp=2", Routes.fileUrl(file, "$origin/v1", "https://192.168.1.10:8443/v1"))
        assertEquals(file, Routes.fileUrl(file, "$origin/v1", "$origin/v1"))
        val other = "https://chat.home.example.evil.example/v1/f/abc"
        assertEquals(other, Routes.fileUrl(other, "$origin/v1", "https://192.168.1.10:8443/v1"))
        assertEquals("https://chat.home.example/v10/x", Routes.fileUrl("https://chat.home.example/v10/x", "$origin/v1", "https://192.168.1.10:8443/v1"))
        // A server at home that was never told an address of its own names itself.
        val lan = "https://192.168.1.10:8443/v1"
        assertEquals("$lan/media/m_1?sig=1", Routes.fileUrl("https://localhost:8443/v1/media/m_1?sig=1", lan, lan))
        assertEquals("$lan/media/m_1?sig=1", Routes.fileUrl("http://127.0.0.1:8080/v1/media/m_1?sig=1", lan, lan))
        for (u in listOf("https://localhost.evil.example/v1/media/a", "https://localhost:1/other", "https://evil.example/https://localhost/v1/media/a")) assertEquals(u, Routes.fileUrl(u, lan, lan))
    }

    @Test
    fun pairing_codes() {
        val c = PairingCode("https://192.168.1.10:8443", "ed25519:abc", "Home")
        val text = c.encode()
        assertTrue(text.startsWith("hfcppair1:") && '=' !in text)
        assertEquals(c, PairingCode.parse(" $text\n"))
        assertNull(PairingCode.parse(text.dropLast(9)))
        assertNull(PairingCode.parse(PairingCode("http://192.168.1.10:8080", "ed25519:abc").encode()))
        assertNull(PairingCode.parse(PairingCode("https://192.168.1.10", "rsa:abc").encode()))
        assertNull(PairingCode.parse("chat.home.example"))
    }

    @Test
    fun the_lock_on_a_vpn() {
        val disc = Discovery(hfcp = "0.1", api = "$origin/v1")
        val good = TlsResult(TlsCheck.EndToEnd, pin.copy(verified = true))
        fun lock(via: String?, d: Discovery = disc, at: String = origin) =
            SecurityLock.of(at, "$at/v1", d, tls = good, local = true, extra = listOfNotNull(ThirdPartyWarnings.via(via, "100.100.1.2:8443")))
        // A VPN of one's own is nobody else's.
        assertEquals(LockState.Secure, lock(null).state)
        val tail = lock("ts.net")
        assertEquals(LockState.ThirdParty, tail.state)
        assertEquals("Tailscale", tail.warnings.single().provider)
        assertEquals(LockState.ThirdParty, lock("some-new-vpn.example").state)
        assertEquals(HostCategory.MIDDLEMAN, assertNotNull(ThirdPartyWarnings.via("ts.net", "x")).level)
        // Whatever the server said, a name on the list counts; an address nobody can place is never green.
        assertEquals("Tailscale", assertNotNull(ThirdPartyWarnings.via(null, "box.tail1234.ts.net:8443")).provider)
        val unknown = assertNotNull(ThirdPartyWarnings.via(null, "100.110.0.9:8443", unknown = true))
        assertTrue(ThirdPartyWarnings.isUnknownVpn(unknown.provider) && !unknown.decrypts)
        assertNull(ThirdPartyWarnings.via(null, "100.101.0.1:8443"), "the server knows it is the household's own")
        assertEquals(listOf(true, true, false, false, false), listOf("100.64.0.1", "100.127.9.9", "100.63.0.1", "100.128.0.1", "100.64.example").map(Routes::sharedRange))
        // A provider in front of the public address stays red at home, however well the local connection checks out.
        assertEquals(LockState.NotSecure, lock(null, at = "https://home.ngrok-free.app").state)
    }

    @Test
    fun on_mobile_data_only_addresses_that_can_answer_there_are_tried() {
        for (h in listOf("192.168.1.10", "10.8.0.1", "172.20.0.2", "100.101.2.3", "169.254.1.1", "::1", "fd00::1", "fe80::1", "nas", "nas.local", "server.home.arpa"))
            assertTrue(Routes.atHomeOnly(h), h)
        for (h in listOf("203.0.113.7", "172.32.0.1", "2001:db8::1", "home.example.org")) assertTrue(!Routes.atHomeOnly(h), h)
        assertTrue(!Routes.anywhere(lan, origin))
        assertTrue(!Routes.anywhere(viaName, "https://other.example"), "dials the address at home")
        // Its own certificate at a forwarded port: works from anywhere.
        assertTrue(Routes.anywhere(lan.copy(url = "https://home.example.org:8443"), origin))
        // The address this phone signed in at has worked on the network it has.
        assertTrue(Routes.anywhere(lan, lan.url))
        assertTrue(Routes.anywhere(lan.copy(kept = true), origin))
    }
}
