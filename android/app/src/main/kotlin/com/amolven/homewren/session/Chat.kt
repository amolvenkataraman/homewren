package com.amolven.homewren.session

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
import com.amolven.homewren.calls.CallManager
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.net.ReachState
import com.amolven.homewren.core.net.TlsResult
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.delivery.Delivery
import com.amolven.homewren.notify.Notifier
import com.amolven.nilaya.ui.NNotices
import kotlinx.coroutines.launch
import java.io.File

/**
 * The app's one chat on Android ([ChatBase] is the part the desktop app shares): the Keystore, the notifications,
 * calls, the background service, and the phone's networks. One per process ([get]); everything here runs on the main
 * thread, which is the store's thread.
 */
class Chat private constructor(private val context: Context) :
    ChatBase(SessionStore(context), File(context.noBackupFilesDir, "chat")) {
    private val handler = Handler(Looper.getMainLooper())

    val settings = Settings(context)
    val notifier = Notifier(context)

    /** Wakes the phone for the connection, only as long as it must (the background service's). */
    val awake = com.amolven.homewren.delivery.KeepAwake(context)
    override val notices get() = notifier
    override val images: Context get() = context

    /** Calls (§6.9): ringing, the call's media (through the server itself), the call's service. */
    val callManager = CallManager(context, this)

    /** Plays voicemail and other audio files in the chats. */
    val voicePlayer = com.amolven.homewren.calls.AudioFilePlayer(context) { callManager.state.value.active }

    /** Files from messages, opened in other apps. */
    val files = MessageFiles(context)

    /** Goes on when the chat is closed meanwhile. */
    fun openFile(file: com.amolven.homewren.core.api.FileRef) {
        appScope.launch { files.open(file) }
    }

    /** Leaving a message after a call here wasn't answered (§6.9). */
    val voicemail = com.amolven.homewren.calls.VoicemailRecorder(context, this)

    /**
     * Shows [s] as if signed in, without connecting or storing anything: only for rendering the screens on the
     * computer (app/src/test/.../shots). Never called by the app.
     */
    @androidx.annotation.VisibleForTesting
    internal fun showForReview(s: SavedSession?, refusal: String? = null, thirdParty: Boolean = true, conn: ConnState = ConnState.Live, tls: TlsResult? = null, reach: ReachState? = null, vpnBlocks: Boolean = false) =
        review(s, refusal, thirdParty, conn, tls, reach, vpnBlocks)

    override fun warningsAcknowledged(key: String): Boolean = settings.warnedAbout(key)
    override fun acknowledgeWarnings(key: String) = settings.setWarnedAbout(key)
    override val deviceName: String get() = deviceName()

    override fun cleartextAllowed(host: String): Boolean =
        android.security.NetworkSecurityPolicy.getInstance().isCleartextTrafficPermitted(host.substringBefore(':'))

    /** When the screen was last touched in the app: presence says away after ten minutes without (§6.12). */
    @Volatile private var lastInput = System.currentTimeMillis()

    /** A touch in the app (MainActivity); coming to the front counts too. */
    fun noteInput() {
        lastInput = System.currentTimeMillis()
        if (session?.sync?.presenceActive == false && foreground) updateActivity()
    }

    /** Tells the server whether the phone is in use; the sync engine sends only changes. */
    override fun updateActivity() {
        val screenOn = context.getSystemService(android.os.PowerManager::class.java)?.isInteractive != false
        val active = com.amolven.homewren.core.state.Presence.active(foreground, screenOn, lastInput, System.currentTimeMillis())
        session?.sync?.setPresenceActive(active)
    }

    // ---------------------------------------------------------------- calls, the service, the system's toast

    override val inCall: Boolean get() = callManager.state.value.phase != CallManager.Phase.Idle
    override fun beforeSignOut() = callManager.hangUp()
    override fun onWipe() {
        callManager.shutdown()
        voicemail.wipe()
        voicePlayer.stop()
        files.wipe()
    }
    override fun onSessionChanged() = Delivery.update(context)
    override fun onFrame() {
        if (!foreground) awake.onMessage()
    }
    override fun onCallsChanged() = callManager.evaluate()
    override fun onCallEvent(event: Event) = callManager.onCallEvent(event)
    override fun onCallPush(conv: String, call: String?, quiet: Boolean) {
        if (quiet && call != null) callManager.quietPush(call)
        callManager.check(conv)
    }

    /** On screen, in the app's own look; with the app in the background, the system's toast is all there is. */
    override fun tell(message: String) {
        if (foreground) NNotices.show(message) else Toast.makeText(context, message, Toast.LENGTH_LONG).show()
    }

    // ---------------------------------------------------------------- the phone's networks (spec §4.1)

    /** One of the phone's networks, for [Reach]. */
    private data class PhoneNetwork(val network: Network) : NetPath {
        override val sockets: javax.net.SocketFactory get() = network.socketFactory
    }

    private var networkCallback: ConnectivityManager.NetworkCallback? = null

    override fun watchNetwork(on: Boolean) = if (on) registerNetwork() else unregisterNetwork()
    override fun holdLocalNetwork() = holdWifi()

    /** The Wi-Fi network the app holds for local addresses, even one without internet that isn't the default. */
    @Volatile private var wifi: Network? = null
    private var wifiCallback: ConnectivityManager.NetworkCallback? = null

    /**
     * The networks worth trying local addresses on: the default one when it can be local (Wi-Fi, Ethernet, a VPN), and
     * the held Wi-Fi when the system prefers another (mobile data, because the Wi-Fi has no internet).
     */
    override fun localNetworks(): List<NetPath?> {
        val cm = context.getSystemService(ConnectivityManager::class.java) ?: return emptyList()
        val active = cm.activeNetwork
        val caps = active?.let(cm::getNetworkCapabilities)
        val near = caps != null && LOCAL_TRANSPORTS.any(caps::hasTransport)
        return buildList {
            wifi?.let { if (it != active) add(PhoneNetwork(it)) } // past a VPN or mobile data, straight onto the Wi-Fi: tried first
            if (near) add(null)
        }
    }

    /** Reconnects at once when the phone gets a network back (Wi-Fi to mobile, airplane mode off). */
    private fun registerNetwork() {
        if (networkCallback != null) return
        val cm = context.getSystemService(ConnectivityManager::class.java) ?: return
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                handler.post {
                    if (!foreground) awake.briefly(com.amolven.homewren.delivery.KeepAwake.ANSWER_MS)
                    repick()
                }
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

    init {
        begin() // last: everything above exists now
        appScope.launch { callManager.state.collect { updatePingRate() } }
    }

    companion object {
        private val LOCAL_TRANSPORTS = listOf(NetworkCapabilities.TRANSPORT_WIFI, NetworkCapabilities.TRANSPORT_ETHERNET, NetworkCapabilities.TRANSPORT_VPN)

        @SuppressLint("StaticFieldLeak") // the application context
        @Volatile private var instance: Chat? = null

        fun get(context: Context): Chat = instance ?: synchronized(this) {
            instance ?: Chat(context.applicationContext).also { instance = it }
        }

        /** The phone's model for the server's device list ("SM-S908B"). */
        fun deviceName(): String = Build.MODEL.trim().ifEmpty { "Android phone" }.take(60)
    }
}
