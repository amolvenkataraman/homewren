package com.amolven.hcp.session

import android.annotation.SuppressLint
import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.widget.Toast
import com.amolven.nilaya.ui.NNotices
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import coil3.SingletonImageLoader
import com.amolven.hcp.calls.CallManager
import com.amolven.hcp.core.api.Discovery
import com.amolven.hcp.core.api.Event
import com.amolven.hcp.core.api.HcpApi
import com.amolven.hcp.core.api.HcpException
import com.amolven.hcp.core.api.Message
import com.amolven.hcp.core.api.ServerAddress
import com.amolven.hcp.core.api.UntrustedCertificateException
import com.amolven.hcp.core.api.userMessage
import com.amolven.hcp.core.cache.Cache
import com.amolven.hcp.core.state.ChatListener
import com.amolven.hcp.core.state.ChatStore
import com.amolven.hcp.core.state.ConnState
import com.amolven.hcp.core.state.Entry
import com.amolven.hcp.core.state.NotificationTracker
import com.amolven.hcp.core.net.HostAllowlist
import com.amolven.hcp.core.api.ThirdPartyWarning
import com.amolven.hcp.core.net.ThirdPartyList
import com.amolven.hcp.core.net.ThirdPartyWarnings
import com.amolven.hcp.core.net.SecurityLock
import com.amolven.hcp.core.net.SecurityReport
import com.amolven.hcp.core.net.TlsBinding
import com.amolven.hcp.core.net.TlsPin
import com.amolven.hcp.core.net.TlsResult
import com.amolven.hcp.core.net.AddressList
import com.amolven.hcp.core.net.LocalRoute
import com.amolven.hcp.core.net.PairingCode
import com.amolven.hcp.core.net.ReachState
import com.amolven.hcp.core.net.Routes
import com.amolven.hcp.core.net.ServerIdentity
import com.amolven.hcp.core.net.isThirdPartyRefusal
import com.amolven.hcp.core.sync.ChatSession
import com.amolven.hcp.ui.ChatHost
import com.amolven.hcp.delivery.Delivery
import com.amolven.hcp.notify.Notifier
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.FlowPreview
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.debounce
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

/**
 * The app's one chat: who is signed in, the store and the session that keeps it current, the cache on disk, the
 * notifications. One per process ([get]); everything here runs on the main thread, which is the store's thread.
 *
 * The connection runs while something holds it ([hold]): the app on screen, the background service. A 401 from any
 * call, a refused WebSocket auth or `session.revoked` for this device means the session is over on the server: the
 * app wipes what it kept (§8: "the client must wipe local data") and the sign-in screen says why.
 */
class Chat private constructor(private val context: Context) : ChatListener, ChatHost {
    private val main = Dispatchers.Main.immediate
    private val handler = Handler(Looper.getMainLooper())
    private val appScope = MainScope()
    private val sessions = SessionStore(context)
    private val cacheFiles = CacheFiles(context)
    private val cacheLock = Mutex()

    val settings = Settings(context)
    override val store = ChatStore()
    val tracker = NotificationTracker(store)
    val notifier = Notifier(context)

    /** Calls (§6.9): ringing, the call's media (through the server itself), the call's service. */
    val callManager = CallManager(context, this)

    /** Plays voicemail and other audio files in the chats. */
    val voicePlayer = com.amolven.hcp.calls.AudioFilePlayer(context) { callManager.state.value.active }

    /** Leaving a message after a call here wasn't answered (§6.9). */
    val voicemail = com.amolven.hcp.calls.VoicemailRecorder(context, this)

    var saved by mutableStateOf(sessions.load())
        private set

    /**
     * Shows [s] as if signed in, without connecting or storing anything: only for rendering the screens on the
     * computer (app/src/test/.../shots). Never called by the app.
     */
    @androidx.annotation.VisibleForTesting
    internal fun showForReview(s: SavedSession?, refusal: String? = null, thirdParty: Boolean = true, conn: ConnState = ConnState.Live, tls: TlsResult? = null, reach: ReachState? = null, vpnBlocks: Boolean = false) {
        _conn.value = conn
        _tls.value = tls
        saved = s
        if (s == null) {
            this.refusal = null
            session = null
            return
        }
        this.refusal = refusal
        refusalThirdParty = thirdParty
        store.setIdentity(s.user, s.deviceId, s.discovery)
        // A session that is never started: nothing syncs, and with the allowlist empty no request could leave anyway.
        HostAllowlist.app.clear()
        _reach.value = reach ?: if (vpnBlocks) null else ReachState(false, s.host)
        _vpnBlocks.value = vpnBlocks
        session = ChatSession(HcpApi(Http.ktor, s.api, s.token), store, CoroutineScope(SupervisorJob()), main, onAuthError = {}, host = s.host)
    }

    /** Why the sign-in screen is showing after having been signed in ("signed out on the server"), or null. */
    override var signedOutNotice by mutableStateOf<String?>(null)
        private set

    override var session by mutableStateOf<ChatSession?>(null)
        private set

    /** The protocol picker asks the server (`GET /v1/lookup`, spec §6.10). */
    override val reachLookup: com.amolven.hcp.ui.ReachLookup = com.amolven.hcp.ui.ServerReach { session?.api }
    override val bridgeAccess: com.amolven.hcp.ui.BridgeAccess = com.amolven.hcp.ui.ServerBridges { session }

    /** Why there is nothing to show yet (no cache, and the first sync keeps failing), or null. */
    override var startError by mutableStateOf<String?>(null)
        private set

    /**
     * Why the server can't be used as it is reached now (`transport.third_party`, `transport.insecure`, or a host on
     * the third-party list, spec §5.4): a blocking screen, like plaintext. Null when all is well.
     */
    override var refusal by mutableStateOf<String?>(null)
        private set

    override var refusalThirdParty by mutableStateOf(true)
        private set

    override fun retryAfterRefusal() {
        refusal = null
        session?.let { cs -> scope?.launch { checkRefused(cs) } }
    }

    override val host: String? get() = saved?.host

    /** Spec §5.4 warn tier: the server, its API or its media on a tunnel or cloud host, or a proxy it reports. */
    override val thirdPartyWarnings: List<ThirdPartyWarning>
        get() {
            val s = saved ?: return emptyList()
            return ThirdPartyWarnings.of(s.origin, s.api, store.discovery ?: s.discovery, HostAllowlist.app.mediaUrls) + viaWarning()
        }

    /** The address in use is, or may be, on a company's VPN (Tailscale); a VPN of one's own is nobody else's. */
    private fun viaWarning(): List<ThirdPartyWarning> = listOfNotNull(_reach.value?.let { ThirdPartyWarnings.via(it.via, it.at, unknown = it.viaUnknown) })

    /** The address in use, for the screens and the lock. One the server's list says nothing about has only itself to go by. */
    private fun reachOf(way: Way): ReachState {
        val r = way.route ?: return ReachState(false, way.shown, viaUnknown = Routes.sharedRange(way.shown.substringBefore(':')))
        return ReachState(true, way.shown, r.via, r.viaUnknown)
    }

    override val userCaHosts: StateFlow<Set<String>> get() = TlsObserver.userCaHosts

    /** Spec §5.4's security lock: green, amber (a provider or a user-installed CA in the path) or red. */
    override fun security(): SecurityReport? {
        val s = saved ?: return null
        return SecurityLock.of(
            s.origin, s.api, store.discovery ?: s.discovery, HostAllowlist.app.mediaUrls, TlsObserver.userCaHosts.value, refusal,
            refusalThirdParty = refusalThirdParty, tls = _tls.value, local = _reach.value?.local == true, extra = viaWarning(),
        )
    }

    private val _tls = MutableStateFlow<TlsResult?>(null)
    override val tlsResult: StateFlow<TlsResult?> get() = _tls

    /**
     * Spec §5.4, detecting TLS termination: asks the server where this connection's TLS ended (`GET /tls-binding`,
     * signed with its long-term key) and compares that with this phone's side of the same connection. The key is
     * pinned on first use, which can catch a decrypting middlebox (red) but never vouches that there is none; only a
     * key the person verified can (not yet offered in the app). Offline: no new result. A statement that doesn't arrive
     * (an error status, or something else in its place) is a blocked check: amber, never green ([TlsResult.blocked]).
     */
    private suspend fun checkTls() {
        val s = withContext(main) { saved } ?: return
        val way = Reach.way ?: return
        // A local address was checked before the app moved there (Reach.probe), against the same key.
        if (way.route != null) {
            withContext(main) { if (saved?.token == s.token && Reach.way === way) _tls.value = way.tls }
            return
        }
        val asked = withContext(Dispatchers.IO) {
            try {
                Reach.ask(way.client, way.api)
            } catch (e: java.io.IOException) {
                null // offline or the connection dropped: try again on the next reconnect
            }
        } ?: return
        val st = asked.statement
        if (st == null) {
            withContext(main) {
                if (saved?.token == s.token && Reach.way === way) {
                    _tls.value = TlsResult(com.amolven.hcp.core.net.TlsCheck.Unchecked, s.tlsPin, s.tlsPin?.fingerprint, blocked = true)
                }
            }
            return
        }
        val seen = asked.seen
        val pin = s.tlsPin ?: TlsPin(st.key, Ed25519.fingerprint(st.key) ?: st.fingerprint, verified = false).takeIf { st.key.startsWith("ed25519:") } ?: return
        val result = TlsBinding.check(st, pin, Ed25519::verify, seen)
        withContext(main) {
            if (saved?.token != s.token) return@withContext // signed out or in elsewhere meanwhile
            if (saved?.tlsPin == null) {
                val pinned = (saved ?: s).copy(tlsPin = pin)
                sessions.save(pinned)
                saved = pinned
            }
            if (Reach.way === way) _tls.value = result
        }
    }

    override fun warningsAcknowledged(key: String): Boolean = settings.warnedAbout(key)
    override fun acknowledgeWarnings(key: String) = settings.setWarnedAbout(key)
    override val deviceName: String get() = deviceName()

    override fun cleartextAllowed(host: String): Boolean =
        android.security.NetworkSecurityPolicy.getInstance().isCleartextTrafficPermitted(host.substringBefore(':'))

    /** Whether the app is on screen (between the activity's onStart and onStop). */
    var foreground by mutableStateOf(false)

    /** When the screen was last touched in the app: presence says away after ten minutes without (§6.12). */
    @Volatile private var lastInput = System.currentTimeMillis()

    /** A touch in the app (MainActivity); coming to the front counts too. */
    fun noteInput() {
        lastInput = System.currentTimeMillis()
        if (session?.sync?.presenceActive == false && foreground) updateActivity()
    }

    /** Tells the server whether the phone is in use; the sync engine sends only changes. */
    fun updateActivity() {
        val screenOn = context.getSystemService(android.os.PowerManager::class.java)?.isInteractive != false
        val active = com.amolven.hcp.core.state.Presence.active(foreground, screenOn, lastInput, System.currentTimeMillis())
        session?.sync?.setPresenceActive(active)
    }

    private val _conn = MutableStateFlow(ConnState.Offline)
    override val conn: StateFlow<ConnState> = _conn

    private var scope: CoroutineScope? = null
    private val holders = mutableSetOf<String>()
    private var networkCallback: ConnectivityManager.NetworkCallback? = null
    private val written = HashMap<String, Long>()

    // Text sends still on their way, kept on disk (Cache.Outbox) so they survive the app being killed.
    /** The outbox file has been read for this session; until then it isn't overwritten. */
    private var outboxLoaded = false
    /** Kept sends not in the store yet: read from disk before the store was ready, or replies typed then. */
    private var unplaced: List<Cache.PendingText> = emptyList()
    private var outboxWritten: List<Cache.PendingText>? = null
    /** Notification replies shown as "Not sent: tap to retry": txn to conversation. */
    private val notSent = HashMap<String, String>()

    init {
        store.listener = this
        saved?.let(::start)
        @OptIn(FlowPreview::class)
        appScope.launch { store.version.debounce(2_000).collect { writeCache() } }
        // The outbox goes to disk at once: a reply from a notification may be all the process does before it's killed.
        appScope.launch { store.version.collect { writeOutbox(); checkNotSent() } }
        appScope.launch { callManager.state.collect { updatePingRate() } }
        // Typing indicators end on their own after a few seconds without news (§6.8).
        appScope.launch {
            while (true) {
                delay(1_000)
                store.expireTyping()
                updateActivity()
            }
        }
    }

    override val lastServer: String get() = sessions.lastServer
    override val lastUsername: String get() = sessions.lastUsername

    // ---------------------------------------------------------------- signing in and out

    /** Reads a server's discovery document, for the sign-in screen (registration, test mode). */
    override suspend fun discover(input: String): Discovery {
        val address = ServerAddress.parse(input) ?: throw IllegalArgumentException("That doesn't look like a server address.")
        // Before sign-in the only host this app may contact is the one typed (HostAllowlist).
        if (saved == null) HostAllowlist.app.beforeSignIn(address.origin)
        confirmed(address)?.let { return HcpApi.discover(it.ktor, address) }
        return try {
            HcpApi.discover(Http.ktor, address)
        } catch (e: java.io.IOException) {
            // Its certificate isn't from an authority: nothing was sent, and the screen offers to check who it is.
            if (generateSequence<Throwable>(e) { it.cause }.take(8).any { it is java.security.cert.CertificateException || it is javax.net.ssl.SSLPeerUnverifiedException }) {
                throw UntrustedCertificateException(address.host, e)
            }
            throw e
        }
    }

    // A server with its own certificate (spec §4.1), before sign-in: who it is, once the person or a pairing code
    // vouched for its key. In memory only, for that one address.
    private var trusted: ServerIdentity? = null

    override suspend fun identify(input: String): ServerIdentity {
        val address = ServerAddress.parse(input)?.takeIf { !it.plainHttp } ?: throw IllegalArgumentException("That doesn't look like a server address.")
        if (saved == null) HostAllowlist.app.beforeSignIn(address.origin)
        return Reach.identify(address.origin)
    }

    override fun trust(identity: ServerIdentity?) {
        trusted = identity
    }

    override var pairing by mutableStateOf<String?>(null)
        private set

    /**
     * A pairing code opened from the camera app or a link, while signed out. Anyone can make one, so the sign-in
     * screen takes only its address, and asks before contacting it.
     */
    fun offerPairing(code: String) {
        if (saved == null && PairingCode.isOne(code)) pairing = PairingCode.parse(code)?.url ?: return NNotices.show("That pairing code isn't complete.")
        else if (saved != null) NNotices.show("Already signed in. Sign out first to use a pairing code.")
    }

    override fun pairingTaken() {
        pairing = null
    }

    /**
     * Reads a pairing code (§4.1): the server at its address has to prove it holds the code's key. An address with a
     * normal certificate is held to the same key.
     */
    override suspend fun pair(code: String): ServerIdentity {
        val c = PairingCode.parse(code) ?: throw IllegalArgumentException("That pairing code isn't complete. Copy it again, all of it.")
        val fingerprint = Ed25519.fingerprint(c.key) ?: throw IllegalArgumentException("That pairing code isn't complete. Copy it again, all of it.")
        if (saved == null) HostAllowlist.app.beforeSignIn(c.url)
        val api = try {
            discover(c.url).api
        } catch (e: UntrustedCertificateException) {
            return Reach.identify(c.url, c.key).also { trusted = it }
        }
        val asked = withContext(Dispatchers.IO) { Reach.ask(Http.okhttp, api) }
        val check = TlsBinding.check(asked.statement, TlsPin(c.key, fingerprint, verified = true), Ed25519::verify, asked.seen).check
        if (asked.statement == null || check == com.amolven.hcp.core.net.TlsCheck.KeyChanged || check == com.amolven.hcp.core.net.TlsCheck.Terminated) {
            throw NotVerifiedException("The server at ${c.url.substringAfter("://")} isn't the one this pairing code is for, or something in between decrypts the connection.")
        }
        return ServerIdentity(c.url, c.key, fingerprint, "").also { trusted = it }
    }

    /** The checked way to a server with its own certificate that the person vouched for; null for any other. */
    private suspend fun confirmed(address: ServerAddress): Way? {
        val t = trusted?.takeIf { it.origin == address.origin && it.spki.isNotEmpty() } ?: return null
        return Reach.probe(LocalRoute(LocalRoute.PINNED, t.origin, spki = listOf(t.spki)), TlsPin(t.key, t.fingerprint, verified = true)) ?: throw NotVerifiedException()
    }

    /** Signs in (registering first when [register]); the password is sent and forgotten. Throws with words for people. */
    override suspend fun signIn(input: String, username: String, password: String, register: Boolean, displayName: String?) {
        val address = ServerAddress.parse(input) ?: throw IllegalArgumentException("That doesn't look like a server address.")
        HostAllowlist.app.beforeSignIn(address.origin)
        val way = confirmed(address)
        val http = way?.ktor ?: Http.ktor
        val disc = HcpApi.discover(http, address)
        val anon = HcpApi.anonymous(http, disc.api)
        val name = username.trim().lowercase()
        if (register) anon.register(name, password, displayName?.trim())
        val login = anon.login(name, password, deviceName())
        val pin = trusted?.takeIf { it.origin == address.origin }?.let { TlsPin(it.key, it.fingerprint, verified = true) }
        val route = way?.route?.let { it.copy(viaUnknown = Routes.sharedRange(it.host)) } // until the server says more
        val s = SavedSession(address.origin, disc.api, login.token, login.device.id, name, login.user, disc, pin, listOfNotNull(route))
        trusted = null
        withContext(main) {
            wipeLocal()
            sessions.save(s)
            sessions.lastServer = input.trim()
            sessions.lastUsername = name
            signedOutNotice = null
            saved = s
            start(s)
            Delivery.update(context)
        }
    }

    /** Refreshes the server's third-party list and refuses the server if it, its API or its media is now on it. */
    private suspend fun checkRefused(cs: ChatSession) {
        val s = saved ?: return
        try {
            cs.refreshBlockedHosts()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (e.isThirdPartyRefusal) withContext(main) { refusalThirdParty = true; refusal = e.userMessage(s.host) }
            return // offline or an older server: the cached and built-in lists still apply
        }
        val listed = ThirdPartyList.app.refusing(s.origin) ?: ThirdPartyList.app.refusing(s.api)
        if (listed != null) withContext(main) { refusalThirdParty = true; refusal = HcpApi.thirdParty(s.host, listed).userMessage(s.host) }
    }

    /** Signs out here, then tells the server (best effort: the device's token stops working there too). */
    fun signOut() {
        callManager.hangUp()
        val api = session?.api
        wipeLocal(endSessionLater = api != null)
        if (api != null) CoroutineScope(Dispatchers.IO).launch {
            // The server is still allowed until this goodbye (and the call's leave) has gone out.
            withTimeoutOrNull(10_000) { runCatching { api.logout() } }
            withContext(main) { HostAllowlist.app.endSession() }
        }
    }

    /** The server ended this session (401, a refused WebSocket auth, `session.revoked`). */
    private fun signedOutOnServer() {
        if (saved == null) return
        wipeLocal()
        signedOutNotice = "This phone was signed out on the server (signed out elsewhere, removed from your devices, or the password changed). Sign in again."
    }

    private fun wipeLocal(endSessionLater: Boolean = false) {
        _tls.value = null
        _reach.value = null
        Reach.way = null
        session?.sync?.stop()
        scope?.cancel()
        scope = null
        session = null
        startError = null
        _conn.value = ConnState.Offline
        unregisterNetwork()
        store.reset()
        tracker.clearAll()
        callManager.shutdown()
        voicemail.wipe()
        notifier.cancelAll()
        written.clear()
        outboxLoaded = false
        unplaced = emptyList()
        outboxWritten = null
        notSent.clear()
        CoroutineScope(Dispatchers.IO).launch { cacheLock.withLock { cacheFiles.clear() } }
        runCatching { SingletonImageLoader.get(context).run { memoryCache?.clear(); diskCache?.clear() } }
        sessions.clear()
        saved = null
        if (!endSessionLater) HostAllowlist.app.clear()
        ThirdPartyList.app.setServer(null)
        refusal = null
        Delivery.update(context)
    }

    // ---------------------------------------------------------------- the session

    private fun start(s: SavedSession) {
        // From here on: this server's origins (HostAllowlist). Calls' media goes to the same server (§6.9 v2).
        allow(s)
        Reach.publicApi = s.api
        // With several addresses (§4.1), nothing goes anywhere until one of them has been checked.
        val first = if (s.routes.isEmpty()) Reach.publicWay(s.origin, s.api) else null
        Reach.way = first
        _reach.value = first?.let(::reachOf)
        val sc = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        scope = sc
        val api = HcpApi(
            if (first == null) nowhere else Http.ktor, s.api, s.token,
            onSignedOut = { handler.post { signedOutOnServer() } },
            onRefused = { e ->
                handler.post {
                    refusalThirdParty = e.code != "transport.insecure"
                    refusal = e.userMessage(s.host)
                }
            },
        )
        val cs = ChatSession(api, store, sc, main, onAuthError = { signedOutOnServer() }, host = s.host)
        session = cs
        sc.launch {
            var was = ConnState.Offline
            cs.sync.state.collect {
                _conn.value = it
                // §5.4: the server's third-party list, after sign-in and on every reconnect; and where TLS ends.
                if (it == ConnState.Live && was != ConnState.Live) {
                    launch { checkRefused(cs) }
                    // The lines I may call from (§10.11), after a cached start too.
                    cs.loadLines()
                    launch {
                        checkTls()
                        refreshAddresses(cs)
                    }
                } else if (it != ConnState.Live && was == ConnState.Live) {
                    withContext(main) { if (!saved?.routes.isNullOrEmpty()) repick() }
                }
                was = it
            }
        }
        sc.launch {
            val (cached, outbox) = cacheLock.withLock { cacheFiles.load(s.deviceId) to cacheFiles.loadOutbox(s.deviceId) }
            withContext(main) {
                if (cached != null) Cache.restore(store, cached.first, cached.second)
                else store.setIdentity(s.user, s.deviceId, s.discovery)
                unplaced = (unplaced + outbox?.sends.orEmpty()).distinctBy { it.txn }
                outboxLoaded = true
            }
            if (s.routes.isNotEmpty()) findWay()
            launch { watchWay() }
            // The server's current discovery document: test mode, limits, domain.
            launch {
                val at = Reach.way ?: return@launch
                runCatching { HcpApi.discover(at.ktor, ServerAddress(at.origin)) }.getOrNull()?.let { d ->
                    withContext(main) { store.updateDiscovery(d.copy(api = saved?.api ?: s.api)) }
                }
            }
            if (ensureReady(cs)) {
                withContext(main) { placeOutbox(cs) }
                withContext(main) { updateConnection() }
                withContext(main) { callManager.evaluate() }
                runCatching { cs.refreshMe() }
            }
        }
    }

    // ---------------------------------------------------------------- local access (spec §4.1)

    private val _reach = MutableStateFlow<ReachState?>(null)

    /** The address in use; null while no address works. */
    override val reach: StateFlow<ReachState?> get() = _reach

    private val _vpnBlocks = MutableStateFlow(false)

    /** Nothing answers, and the VPN (or "Block connections without VPN") forbade going straight to the Wi-Fi. */
    override val vpnBlocks: StateFlow<Boolean> get() = _vpnBlocks

    /** Between addresses: requests fail at once and are retried once an address has been checked. */
    private val nowhere by lazy {
        Reach.ktor(
            Http.okhttp.newBuilder().dispatcher(okhttp3.Dispatcher())
                .apply { interceptors().add(0, okhttp3.Interceptor { throw java.io.IOException("No checked way to the server right now.") }) }.build(),
        )
    }

    private var picking: Job? = null

    /** The Wi-Fi network the app holds for local addresses, even one without internet that isn't the default. */
    @Volatile private var wifi: Network? = null
    private var wifiCallback: ConnectivityManager.NetworkCallback? = null

    private fun allow(s: SavedSession) = HostAllowlist.app.signedIn(s.origin, s.api, *s.routes.map { it.url }.toTypedArray())

    /**
     * The networks worth trying local addresses on: the default one when it can be local (Wi-Fi, Ethernet, a VPN), and
     * the held Wi-Fi when the system prefers another (mobile data, because the Wi-Fi has no internet).
     */
    private fun localNetworks(): List<Network?> {
        val cm = context.getSystemService(ConnectivityManager::class.java) ?: return emptyList()
        val active = cm.activeNetwork
        val caps = active?.let(cm::getNetworkCapabilities)
        val near = caps != null && LOCAL_TRANSPORTS.any(caps::hasTransport)
        return buildList {
            wifi?.let { if (it != active) add(it) } // past a VPN or mobile data, straight onto the Wi-Fi: tried first
            if (near) add(null)
        }
    }

    /** Looks for the best address again (soon, once): the network changed, or the connection dropped. */
    private fun repick() {
        val s = saved ?: return
        val sc = scope ?: return
        if (s.routes.isEmpty()) {
            session?.sync?.kick()
            return
        }
        // A call that works stays where it is: moving would interrupt it.
        if (_conn.value == ConnState.Live && callManager.state.value.phase != CallManager.Phase.Idle) return
        picking?.cancel()
        picking = sc.launch {
            delay(300) // a network coming up says so several times
            findWay()
        }
    }

    private suspend fun findWay() {
        val s = withContext(main) { saved } ?: return
        val found = Reach.pick(s, localNetworks())
        withContext(main) { if (saved?.token == s.token) use(found) else found?.let { if (it.route != null) it.drop() } }
    }

    /** Moves the session to [way]: same token, same position in the events, same sends still on their way (§4.1). */
    private fun use(way: Way?) {
        val cs = session ?: return
        val s = saved ?: return
        val now = Reach.way
        _vpnBlocks.value = way == null && Reach.forbidden
        if (way == null) {
            // Nothing answers. A live connection stays; otherwise nothing is sent until an address has been checked.
            if (_conn.value == ConnState.Live || now == null) return
            Reach.way = null
            _reach.value = null
            cs.api.endpoint = HcpApi.Endpoint(nowhere, s.api)
            now.drop()
            return
        }
        if (now != null && now.route == way.route && now.network == way.network) {
            if (way.route != null) way.drop() // the same address again: keep the client and its connections
            cs.sync.kick()
            return
        }
        Reach.way = way
        _reach.value = reachOf(way)
        _tls.value = way.tls
        cs.api.endpoint = HcpApi.Endpoint(way.ktor, way.api)
        now?.drop()
        cs.sync.reconnect()
    }

    /**
     * While nothing works, look again now and then (each look is a few packets); on the public address with the app on
     * screen, see every few minutes whether a local one is back.
     */
    private suspend fun watchWay() {
        var ticks = 0
        while (true) {
            delay(5_000)
            ticks++
            withContext(main) {
                if (saved?.routes.isNullOrEmpty() || holders.isEmpty() || picking?.isActive == true) return@withContext
                val live = _conn.value == ConnState.Live
                if (!live && (foreground || ticks % 6 == 0)) repick()
                else if (live && foreground && _reach.value?.local == false && ticks % 36 == 0 && localNetworks().isNotEmpty()) repick()
            }
        }
    }

    /** Reads the server's addresses (§4.1) after each connect and keeps them, for the next time the internet is down. */
    private suspend fun refreshAddresses(cs: ChatSession) {
        val list = try {
            cs.api.addresses()
        } catch (e: CancellationException) {
            throw e
        } catch (e: HcpException) {
            if (e.status == 404) null else return // null: a server without local access
        } catch (e: Exception) {
            return
        }
        withContext(main) {
            val s = saved ?: return@withContext
            val pin = s.tlsPin ?: return@withContext
            if (session !== cs) return@withContext
            val next = adopt(s, list ?: AddressList(key = pin.key))
            if (next == s) return@withContext
            sessions.save(next)
            saved = next
            allow(next)
            Reach.publicApi = next.api
            updateConnection()
            holdWifi()
            if (_reach.value?.local != true) repick()
        }
    }

    // ---------------------------------------------------------------- loading and connecting

    /** A first sync when there's no cache, retried until it works or the session ends. */
    private suspend fun ensureReady(cs: ChatSession): Boolean {
        var wait = 2_000L
        while (true) {
            if (withContext(main) { store.ready }) return true
            try {
                cs.bootstrap()
                withContext(main) { startError = null }
                return true
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (e is HcpException && e.signedOut) return false
                withContext(main) { startError = e.userMessage(saved?.host ?: "the server") }
                delay(wait)
                wait = minOf(wait * 2, 60_000L)
            }
        }
    }

    /** Keeps the connection open while [tag] holds it ("ui", "service"). */
    fun hold(tag: String) {
        holders += tag
        updateConnection()
        if (_reach.value?.local != true && !saved?.routes.isNullOrEmpty()) repick()
        session?.sync?.kick()
    }

    fun release(tag: String) {
        holders -= tag
        updateConnection()
    }

    private fun updateConnection() {
        val cs = session ?: return
        updatePingRate()
        val want = holders.isNotEmpty() && store.ready
        if (want && !cs.sync.running) {
            cs.sync.start()
            registerNetwork()
        } else if (!want && cs.sync.running) {
            cs.sync.stop()
            unregisterNetwork()
        }
    }

    /**
     * Battery: the WebSocket pings every 25 s while the app is on screen or a call is ringing or on, and every 3
     * minutes when only the background service holds it (SyncEngine.Timing). hcpd and the proxy keep an idle socket
     * open far longer than that.
     */
    private fun updatePingRate() {
        val fast = "ui" in holders || callManager.state.value.phase != com.amolven.hcp.calls.CallManager.Phase.Idle
        session?.sync?.setUiVisible(fast)
    }

    /** Reconnects at once when the phone gets a network back (Wi-Fi to mobile, airplane mode off). */
    private fun registerNetwork() {
        if (networkCallback != null) return
        val cm = context.getSystemService(ConnectivityManager::class.java) ?: return
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                handler.post { repick() }
            }

            override fun onLost(network: Network) {
                handler.post { if (!saved?.routes.isNullOrEmpty()) repick() }
            }
        }
        runCatching { cm.registerDefaultNetworkCallback(cb) }.onSuccess { networkCallback = cb }
        holdWifi()
    }

    /**
     * Keeps Wi-Fi up for the server's local addresses (§4.1): asks Android for a Wi-Fi network without requiring that
     * it has internet, so it stays connected and usable by this app while everything else uses mobile data. Only while
     * the app is connected to a server that has local addresses.
     */
    private fun holdWifi() {
        if (networkCallback == null || saved?.routes.isNullOrEmpty()) return letWifiGo()
        if (wifiCallback != null) return
        val cm = context.getSystemService(ConnectivityManager::class.java) ?: return
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                wifi = network
                handler.post { repick() }
            }

            override fun onLost(network: Network) {
                if (wifi == network) wifi = null
                handler.post { repick() }
            }
        }
        val request = NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
            .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET).build()
        runCatching { cm.requestNetwork(request, cb) }.onSuccess { wifiCallback = cb }
    }

    private fun letWifiGo() {
        val cb = wifiCallback ?: return
        wifiCallback = null
        wifi = null
        runCatching { context.getSystemService(ConnectivityManager::class.java)?.unregisterNetworkCallback(cb) }
    }

    private fun unregisterNetwork() {
        letWifiGo()
        val cb = networkCallback ?: return
        networkCallback = null
        runCatching { context.getSystemService(ConnectivityManager::class.java)?.unregisterNetworkCallback(cb) }
    }

    // ---------------------------------------------------------------- the cache

    private fun writeCache() {
        val head = Cache.head(store) ?: return
        val changed = store.conversations().filter { written[it.id] != it.rev }.mapNotNull { e ->
            Cache.conv(store, e.id)?.let { Triple(e.id, e.rev, it) }
        }
        val device = store.deviceId
        CoroutineScope(Dispatchers.IO).launch {
            cacheLock.withLock {
                if (saved?.deviceId != device) return@withLock
                runCatching {
                    for ((id, _, conv) in changed) cacheFiles.writeConv(id, conv)
                    cacheFiles.writeHead(head)
                }.onSuccess { withContext(main) { for ((id, rev, _) in changed) written[id] = rev } }
            }
        }
    }

    /** Sends kept from before (or typed before the store was ready) go back into the store and out again. */
    private fun placeOutbox(cs: ChatSession) {
        if (unplaced.isEmpty() || !store.ready) return
        cs.resume(unplaced)
        unplaced = emptyList()
        writeOutbox()
    }

    private fun writeOutbox() {
        if (!outboxLoaded) return
        val s = saved ?: return
        val sends = (Cache.pendingTexts(store) + unplaced).distinctBy { it.txn }
        if (sends == outboxWritten) return
        outboxWritten = sends
        val outbox = Cache.Outbox(deviceId = s.deviceId, sends = sends)
        CoroutineScope(Dispatchers.IO).launch {
            cacheLock.withLock { if (saved?.deviceId == outbox.deviceId) runCatching { cacheFiles.writeOutbox(outbox) } }
        }
    }

    /** A notification reply shown as not sent went after all (retried in the background): its notification goes. */
    private fun checkNotSent() {
        if (notSent.isEmpty()) return
        val gone = notSent.filter { (txn, conv) -> store.pending(conv, txn) == null && unplaced.none { it.txn == txn } }
        for ((txn, conv) in gone) {
            notSent.remove(txn)
            tracker.clear(conv)
        }
        if (gone.isNotEmpty()) flushNotifications()
    }

    // ---------------------------------------------------------------- what the screens and notifications need

    /** The chat on screen (null when none, or the app is in the background): its notifications are not shown. */
    fun setOnScreen(conv: String?) {
        tracker.onScreen = conv
        flushNotifications()
    }

    /** A push said `quiet` (do not disturb, §6.12): what it brings shows without sound. */
    private var pushQuiet = false

    private fun flushNotifications() {
        val me = store.me ?: return
        val quiet = pushQuiet || store.quiet()
        for ((conv, thread) in tracker.drain()) {
            if (thread == null) notifier.cancel(conv) else notifier.show(thread, me, quiet = quiet)
        }
    }

    /** Waits (a little) for the store to be usable: a notification action can start the process from cold. */
    private suspend fun awaitReady(): ChatSession? {
        repeat(80) {
            val (cs, gone) = withContext(main) { session?.takeIf { store.ready } to (saved == null) }
            if (cs != null) return cs
            if (gone) return null
            delay(100)
        }
        return null
    }

    /**
     * Inline reply from a notification, or its "Not sent: tap to retry" ([txn] then is the first try's): sent with
     * that txn like any message, kept in the outbox until the server has it. True once it has; otherwise the
     * notification says "Not sent: tap to retry" while the send keeps retrying in the background (or stays failed,
     * if the server refused it).
     */
    suspend fun replyFromNotification(conv: String, text: String, txn: String = com.amolven.hcp.core.text.Texts.newTxn()): Boolean {
        val sent = deliver(conv, text, txn)
        withContext(main) {
            if (sent) {
                notSent.remove(txn)
                tracker.clear(conv)
                flushNotifications()
            } else if (saved != null) {
                notSent[txn] = conv
                val title = tracker.thread(conv)?.title ?: store.entry(conv)?.let(store::title) ?: "Message"
                notifier.notSent(conv, title, text, txn)
            }
        }
        return sent
    }

    private suspend fun deliver(conv: String, text: String, txn: String): Boolean {
        val cs = awaitReady()
        if (cs == null) {
            // Not ready (no network at a cold start, say): keep it, it goes when the session is.
            withContext(main) {
                if (saved != null && outboxLoaded && unplaced.none { it.txn == txn }) {
                    unplaced = unplaced + Cache.PendingText(txn, conv, text.trim(), null, com.amolven.hcp.core.text.now().toString())
                    writeOutbox()
                }
            }
            return false
        }
        val started = withContext(main) {
            placeOutbox(cs)
            val p = store.pending(conv, txn)
            when {
                p != null -> { cs.retry(conv, txn); true }
                else -> cs.send(conv, text, txn = txn) != null
            }
        }
        if (!started) return false
        // Up to 9 s (a broadcast receiver has 10): done when the server has it, or it failed.
        val done = withTimeoutOrNull(9_000) {
            var p = withContext(main) { store.pending(conv, txn) }
            while (p != null && p.status != com.amolven.hcp.core.state.Pending.Status.Failed) {
                delay(200)
                p = withContext(main) { store.pending(conv, txn) }
            }
            p == null
        }
        return done == true
    }

    /** "Mark read" on a notification: up to [n], or everything known. */
    suspend fun markReadFromNotification(conv: String, n: Long) {
        val cs = awaitReady() ?: return
        val upTo = withContext(main) { maxOf(n, store.entry(conv)?.let { store.lastMessage(it)?.n } ?: 0L) }
        cs.markRead(conv, upTo)
        withContext(main) {
            tracker.read(conv, upTo)
            flushNotifications()
        }
    }

    /**
     * The seam for push wake-ups (UnifiedPush, later): a push carries ids only (§6.7), so fetch the message with our
     * own token and treat it as if it had come over the WebSocket.
     */
    suspend fun onPushMessage(conv: String, messageId: String, quiet: Boolean = false) {
        val cs = awaitReady() ?: return
        val m: Message = cs.message(messageId) ?: return
        withContext(main) {
            pushQuiet = quiet
            try {
                store.upsertMessage(m.copy(conv = m.conv.ifBlank { conv }), live = true)
                flushNotifications()
            } finally {
                pushQuiet = false
            }
        }
    }

    /**
     * A push's decrypted payload (§6.7): ids only. `quiet: true` (do not disturb) means wake and sync, but no sound,
     * no pop-up and no ringing.
     */
    suspend fun onPush(json: String) {
        val p = com.amolven.hcp.core.state.PushPayload.parse(json) ?: return
        val conv = p.conv ?: return
        when (p.type) {
            "msg" -> p.id?.let { onPushMessage(conv, it, p.quiet) }
            "call" -> withContext(main) {
                val call = p.call
                if (p.quiet && call != null) callManager.quietPush(call)
                callManager.check(conv)
            }
        }
    }

    // ---------------------------------------------------------------- ChatListener (the store's thread)

    override fun onMessage(entry: Entry, message: Message, kind: String) = tracker.message(entry, message, kind)

    override fun onRead(conv: String, addr: String, n: Long, mine: Boolean) {
        if (mine) tracker.read(conv, n)
    }

    override fun onBatch() {
        flushNotifications()
        callManager.evaluate()
    }

    override fun onRevoked() {
        handler.post { signedOutOnServer() }
    }

    override fun onDropped(conv: String, byMe: Boolean, title: String) {
        tracker.clear(conv)
        flushNotifications()
        // On screen, in the app's own look; with the app in the background, the system's toast is all there is.
        if (!byMe) {
            if (foreground) NNotices.show("You were removed from $title") else Toast.makeText(context, "You were removed from $title", Toast.LENGTH_LONG).show()
        }
    }

    override fun onCallEvent(event: Event) = callManager.onCallEvent(event)

    companion object {
        private val LOCAL_TRANSPORTS = listOf(NetworkCapabilities.TRANSPORT_WIFI, NetworkCapabilities.TRANSPORT_ETHERNET, NetworkCapabilities.TRANSPORT_VPN)

        /**
         * [s] with the addresses the server just listed. Signed in at a local address (no internet that day): its
         * public address becomes the session's, and the local one stays as one of its local addresses, whether or
         * not the server lists it. Another server's list changes nothing.
         */
        internal fun adopt(s: SavedSession, list: AddressList): SavedSession {
            if (s.tlsPin == null || list.key != s.tlsPin.key) return s
            val pub = list.public?.let(ServerAddress::parse)?.takeIf { !it.plainHttp }
            val api = list.api?.trimEnd('/')
            // Signed in at an address with the server's own certificate, which it proved with this key.
            val here = s.routes.firstOrNull { it.pinned && it.url == s.origin }
            val move = here != null && pub != null && api != null && ServerAddress.parse(api)?.origin == pub.origin
            val at = if (move) s.copy(origin = pub!!.origin, api = api!!) else s
            return at.copy(routes = Routes.keep(list, s.tlsPin, at.origin, here ?: s.routes.firstOrNull { it.kept }))
        }

        @SuppressLint("StaticFieldLeak") // the application context
        @Volatile private var instance: Chat? = null

        fun get(context: Context): Chat = instance ?: synchronized(this) {
            instance ?: Chat(context.applicationContext).also { instance = it }
        }

        /** The phone's model for the server's device list ("SM-S908B"). */
        fun deviceName(): String = Build.MODEL.trim().ifEmpty { "Android phone" }.take(60)
    }
}
