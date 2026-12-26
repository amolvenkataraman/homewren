package com.amolven.homewren.ui

import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.ThirdPartyWarning
import com.amolven.homewren.core.net.SecurityReport
import kotlinx.coroutines.flow.StateFlow
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.sync.ChatSession

/**
 * What the shared screens need from the app around them: the session and store (core), sign-in, and the few
 * platform answers. Android's `Chat` implements it; an iOS app would implement it the same way. Properties backed by
 * Compose state (session, host, notices) recompose the screens when they change.
 */
interface ChatHost {
    val store: ChatStore
    val session: ChatSession?
    val conn: StateFlow<ConnState>

    /** The signed-in server as shown to people (`chat.home.example:8443`), or null when signed out. */
    val host: String?
    val startError: String?
    val signedOutNotice: String?
    val lastServer: String
    val lastUsername: String

    /**
     * Why the server can't be used as it is reached now (a third party in the path, spec §5.4, or plaintext):
     * the app shows [RefusedScreen] instead of the chats while it is set.
     */
    val refusal: String?

    /** Clears [refusal] and checks again (the operator may have fixed the server). */
    fun retryAfterRefusal()

    /** Who else is in the path of the signed-in server (spec §5.4, warn tier); empty when nobody is. */
    val thirdPartyWarnings: List<ThirdPartyWarning>

    /** Whether [refusal] is about an untrusted third party (else: no encryption, `transport.insecure`). */
    val refusalThirdParty: Boolean

    /** Hosts whose certificate chains to a CA installed on the phone (the security lock shows amber for them). */
    val userCaHosts: StateFlow<Set<String>>

    /** The security lock for the signed-in session (spec §5.4), or null when signed out. */
    fun security(): SecurityReport?

    /** The phone's own check of where TLS ends (spec §5.4, `GET /tls-binding`); null until it has run. */
    val tlsResult: StateFlow<com.amolven.homewren.core.net.TlsResult?> get() = NoTlsResult

    /** Whether the person has seen the warning for [key] ([warningKey]: a server and its providers; remembered). */
    fun warningsAcknowledged(key: String): Boolean
    fun acknowledgeWarnings(key: String)

    /** How this device is listed on the server ("Pixel 8"). */
    val deviceName: String

    suspend fun discover(input: String): Discovery
    suspend fun signIn(input: String, username: String, password: String, register: Boolean, displayName: String?)

    /** Where the app is connected now: a local address or the public one (spec §4.1); null while neither works. */
    val reach: StateFlow<com.amolven.homewren.core.net.ReachState?> get() = NoReach

    /** The server can't be reached because a VPN on this phone keeps the app off the home Wi-Fi. */
    val vpnBlocks: StateFlow<Boolean> get() = No

    /**
     * Who answers at an address with its own certificate (spec §4.1): its key's fingerprint, for the person to compare.
     * Sends nothing personal and trusts nothing.
     */
    suspend fun identify(input: String): com.amolven.homewren.core.net.ServerIdentity = throw UnsupportedOperationException()

    /** The person said the fingerprints match: that address is accepted, with that key only, for this sign-in. */
    fun trust(identity: com.amolven.homewren.core.net.ServerIdentity?) {}

    /** Checks the server a pairing code (`hfcppair1:…`) names against the code's key, and trusts it for this sign-in. */
    suspend fun pair(code: String): com.amolven.homewren.core.net.ServerIdentity = throw UnsupportedOperationException()

    /** The server address in a pairing code opened from outside the app: for the person to accept or not, before any contact. */
    val pairing: String? get() = null
    fun pairingTaken() {}

    /** Whether this build may use plain http to [host] (Android: the debug build's network security config only). */
    fun cleartextAllowed(host: String): Boolean

    /**
     * Your server's answer to "what does this address's domain run, and what may I use there" (the protocol picker).
     * Null until the server has that API (planned as `GET /v1/lookup`): then the new-chat screen doesn't offer a
     * choice and starts HFCP chats with remote addresses as before.
     */
    val reachLookup: ReachLookup? get() = null

    /** My bridges and `net/…` in New chat (§10); null where there is no server to ask. */
    val bridgeAccess: BridgeAccess? get() = null
}

/** For hosts that don't check TLS (the computer-rendered screens). */
private val NoTlsResult = kotlinx.coroutines.flow.MutableStateFlow<com.amolven.homewren.core.net.TlsResult?>(null)
private val NoReach = kotlinx.coroutines.flow.MutableStateFlow<com.amolven.homewren.core.net.ReachState?>(null)
private val No = kotlinx.coroutines.flow.MutableStateFlow(false)
