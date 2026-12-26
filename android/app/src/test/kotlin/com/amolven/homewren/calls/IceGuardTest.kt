package com.amolven.homewren.calls

import com.amolven.homewren.core.api.BlockedHost
import com.amolven.homewren.core.api.BlockedHosts
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.ThirdPartyList
import org.webrtc.PeerConnection
import java.io.File
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/**
 * Proof that a call's PeerConnection gets an empty ICE server list (spec §6.9): media goes only to the HFCP server
 * itself, with no STUN or TURN, whatever anyone supplies.
 */
class IceGuardTest {
    private val server = "https://chat.home.example/v1"

    @BeforeTest
    fun signIn() = HostAllowlist.app.signedIn(server)

    @AfterTest
    fun signOut() = HostAllowlist.app.clear()

    private fun hosts(config: PeerConnection.RTCConfiguration): List<String> = config.iceServers.flatMap { it.urls }
    private fun ice(vararg urls: String) = PeerConnection.IceServer.builder(urls.toList()).createIceServer()

    @Test
    fun `a call's configuration has no ICE servers and one bundled transport`() {
        val c = IceGuard.rtcConfig()
        assertTrue(c.iceServers.isEmpty())
        assertEquals(PeerConnection.SdpSemantics.UNIFIED_PLAN, c.sdpSemantics)
        assertEquals(PeerConnection.BundlePolicy.MAXBUNDLE, c.bundlePolicy)
        assertEquals(PeerConnection.RtcpMuxPolicy.REQUIRE, c.rtcpMuxPolicy)
    }

    @Test
    fun `whatever list it is given, the final list is empty`() {
        val given = PeerConnection.RTCConfiguration(
            listOf(
                ice("turn:chat.home.example:3478?transport=udp"), // even the operator's own (a later version may allow it)
                ice("stun:stun.l.google.com:19302"),
                ice("turn:global.turn.twilio.com:3478?transport=udp"),
            ),
        )
        assertEquals(emptyList(), hosts(IceGuard.check(given)))
        HostAllowlist.app.clear()
        val google = PeerConnection.RTCConfiguration(listOf(ice("stun:stun1.l.google.com:19302")))
        assertEquals(emptyList(), hosts(IceGuard.check(google)), "signed out too")
    }

    @Test
    fun `the call engine makes its PeerConnection only from IceGuard`() {
        // Source check: the one createPeerConnection call takes IceGuard's configuration, and nothing names a STUN or TURN URL.
        val src = File("src/main/kotlin/com/amolven/homewren/calls/CallMedia.kt").readText()
        assertEquals(1, Regex("createPeerConnection\\(").findAll(src).count())
        assertTrue("createPeerConnection(IceGuard.rtcConfig()" in src)
        assertTrue(!Regex("\"(stun|turns?):").containsMatchIn(src))
    }

    @Test
    fun `the later self-hosted TURN rule keeps only our own hosts and never a listed third party`() {
        val servers = listOf(
            ice("turn:chat.home.example:3478?transport=udp"),
            ice("stun:stun.l.google.com:19302"),
            ice("turn:chat.home.example:3478", "turn:relay.example.net:3478"), // one foreign URL taints the entry
        )
        assertEquals(listOf("turn:chat.home.example:3478?transport=udp"), IceGuard.allowedOnly(servers, HostAllowlist.app).flatMap { it.urls })
        ThirdPartyList.app.setServer(BlockedHosts(hosts = listOf(BlockedHost("chat.home.example", "rtc", custom = true))))
        try {
            assertEquals(emptyList(), IceGuard.allowedOnly(servers, HostAllowlist.app))
        } finally {
            ThirdPartyList.app.setServer(null)
        }
    }
}
