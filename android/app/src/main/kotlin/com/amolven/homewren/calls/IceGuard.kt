package com.amolven.homewren.calls

import android.util.Log
import com.amolven.homewren.core.net.HostAllowlist
import org.webrtc.PeerConnection

/**
 * The ICE half of "no third party in the transport" (spec §6.9, Transport). Media always goes through the HFCP server
 * itself (it is the call's media server: phone → server → phones), which the phone reaches directly at the addresses
 * in the server's offer (UDP 7882, ICE over TCP 7881), so there is no STUN or TURN at all: every PeerConnection gets
 * an empty ICE server list. The plain WebRTC library adds no servers of its own (unlike SDKs that fall back to
 * Google's STUN servers), and [check] empties whatever list it is given anyway, logging what it drops. A TURN relay
 * inside the server may come later (§6.9 "Later"); then [allowedOnly] (the server's own hosts, never a listed third
 * party) is the rule to switch to.
 */
object IceGuard {
    private const val TAG = "HomewrenIceGuard"

    /** The configuration for a call's PeerConnection: no ICE servers, one bundled transport. */
    fun rtcConfig(): PeerConnection.RTCConfiguration = check(
        PeerConnection.RTCConfiguration(emptyList()).apply {
            sdpSemantics = PeerConnection.SdpSemantics.UNIFIED_PLAN
            bundlePolicy = PeerConnection.BundlePolicy.MAXBUNDLE
            rtcpMuxPolicy = PeerConnection.RtcpMuxPolicy.REQUIRE
            // Moving between Wi-Fi and a VPN mid-call: the new network is tried against the server's other addresses
            // (it offers the LAN's and the VPN's from the start), and media goes on there.
            continualGatheringPolicy = PeerConnection.ContinualGatheringPolicy.GATHER_CONTINUALLY
        },
    )

    /** Empties [config]'s ICE server list, logging what it drops. Every PeerConnection the app makes passes here. */
    fun check(config: PeerConnection.RTCConfiguration): PeerConnection.RTCConfiguration {
        val dropped = config.iceServers.orEmpty()
        if (dropped.isNotEmpty()) runCatching { Log.w(TAG, "Dropped ICE servers ${dropped.flatMap { it.urls }}: calls use none (spec §6.9)") }
        config.iceServers = emptyList()
        return config
    }

    /** For a later TURN inside the server (§6.9): the servers in [servers] whose every URL is on [allowlist]; the others are dropped and logged. */
    fun allowedOnly(servers: List<PeerConnection.IceServer>, allowlist: HostAllowlist): List<PeerConnection.IceServer> =
        servers.filter { s ->
            val ok = s.urls.isNotEmpty() && s.urls.all(allowlist::allowsIce)
            if (!ok) runCatching { Log.w(TAG, "Dropped ICE server ${s.urls}: not this server's") }
            ok
        }
}
