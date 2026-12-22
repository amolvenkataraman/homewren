package com.amolven.hcp.core

import com.amolven.hcp.core.api.Discovery
import com.amolven.hcp.core.api.HostCategory
import com.amolven.hcp.core.net.AddressList
import com.amolven.hcp.core.net.LocalRoute
import com.amolven.hcp.core.net.LockState
import com.amolven.hcp.core.net.PairingCode
import com.amolven.hcp.core.net.Routes
import com.amolven.hcp.core.net.SecurityLock
import com.amolven.hcp.core.net.ThirdPartyWarnings
import com.amolven.hcp.core.net.TlsCheck
import com.amolven.hcp.core.net.TlsPin
import com.amolven.hcp.core.net.TlsResult
import com.amolven.hcp.core.net.TlsSeen
import com.amolven.hcp.core.net.TlsStatement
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
    }

    @Test
    fun pairing_codes() {
        val c = PairingCode("https://192.168.1.10:8443", "ed25519:abc", "Home")
        val text = c.encode()
        assertTrue(text.startsWith("hcppair1:") && '=' !in text)
        assertEquals(c, PairingCode.parse(" $text\n"))
        assertNull(PairingCode.parse(text.dropLast(9)))
        assertNull(PairingCode.parse(PairingCode("http://192.168.1.10:8080", "ed25519:abc").encode()))
        assertNull(PairingCode.parse(PairingCode("https://192.168.1.10", "rsa:abc").encode()))
        assertNull(PairingCode.parse("chat.home.example"))
    }

    @Test
    fun the_lock_on_a_vpn() {
        val disc = Discovery(hcp = "0.1", api = "$origin/v1")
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
        // A provider in front of the public address stays red at home, however well the local connection checks out.
        assertEquals(LockState.NotSecure, lock(null, at = "https://home.ngrok-free.app").state)
    }
}
