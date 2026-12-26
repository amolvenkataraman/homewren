package com.amolven.homewren.calls

import android.content.Context
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.calls.Recordings
import com.amolven.homewren.core.sync.SyncEngine
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import org.webrtc.AudioTrack
import org.webrtc.Camera2Enumerator
import org.webrtc.CameraVideoCapturer
import org.webrtc.DataChannel
import org.webrtc.DefaultVideoDecoderFactory
import org.webrtc.DefaultVideoEncoderFactory
import org.webrtc.EglBase
import org.webrtc.IceCandidate
import org.webrtc.MediaConstraints
import org.webrtc.MediaStream
import org.webrtc.MediaStreamTrack
import org.webrtc.PeerConnection
import org.webrtc.PeerConnectionFactory
import org.webrtc.RtpReceiver
import org.webrtc.RtpTransceiver
import org.webrtc.SdpObserver
import org.webrtc.SessionDescription
import org.webrtc.SurfaceTextureHelper
import org.webrtc.VideoSource
import org.webrtc.VideoTrack
import org.webrtc.audio.JavaAudioDeviceModule
import java.io.IOException
import java.security.SecureRandom
import java.util.concurrent.Executors
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** The WebRTC library, set up once per process: its EGL context (shared with the video views) and its factory. */
object Rtc {
    @Volatile private var made: Pair<EglBase, PeerConnectionFactory>? = null

    /** The first call's request for it takes a moment: call it off the main thread. */
    fun get(context: Context): Pair<EglBase, PeerConnectionFactory> = made ?: synchronized(this) {
        made ?: run {
            val app = context.applicationContext
            PeerConnectionFactory.initialize(PeerConnectionFactory.InitializationOptions.builder(app).createInitializationOptions())
            val egl = EglBase.create()
            val adm = JavaAudioDeviceModule.builder(app)
                .setUseHardwareAcousticEchoCanceler(JavaAudioDeviceModule.isBuiltInAcousticEchoCancelerSupported())
                .setUseHardwareNoiseSuppressor(JavaAudioDeviceModule.isBuiltInNoiseSuppressorSupported())
                .createAudioDeviceModule()
            val factory = PeerConnectionFactory.builder()
                .setAudioDeviceModule(adm)
                .setVideoEncoderFactory(DefaultVideoEncoderFactory(egl.eglBaseContext, true, true))
                .setVideoDecoderFactory(DefaultVideoDecoderFactory(egl.eglBaseContext))
                .createPeerConnectionFactory()
            (egl to factory).also { made = it }
        }
    }

    val eglContext: EglBase.Context? get() = made?.first?.eglBaseContext
}

/** Whose track a mid carries now (`tracks` in `call.offer` and `call.roster`, §6.9). */
@Serializable
data class TrackInfo(val device: String = "", val addr: String = "", val source: String = "")

/** One media session in the call (`call.roster`'s `people`). */
@Serializable
data class RosterEntry(
    val device: String = "",
    val user: String = "",
    val addr: String = "",
    val audio: Boolean = false,
    val video: Boolean = false,
    val screen: Boolean = false,
    val connected: Boolean = false,
)

/** Someone in the call as the screens draw them: one device. */
data class Peer(
    val identity: String,
    val local: Boolean,
    val addr: String?,
    val speaking: Boolean,
    val micOn: Boolean,
    val cameraOn: Boolean,
    val video: VideoTrack?,
    val mirror: Boolean,
)

/**
 * What [block] returns, run in this scope, or null when it takes longer than [ms]. It isn't stopped then: a library
 * waiting for Android can't be. Whoever closes the scope cleans up after it.
 */
internal suspend fun <T> CoroutineScope.within(ms: Long, block: suspend () -> T): T? {
    val work = async { block() }
    return withTimeoutOrNull(ms) { work.await() }
}

/**
 * This device's media in one call (§6.9, Calls profile v2; the web client's `call.ts` is the model). One
 * PeerConnection to the HFCP server itself, which is the call's media server: no ICE servers at all (no STUN, no
 * TURN), negotiated over the HFCP WebSocket ([SyncEngine.sendCall], `call.*` frames). The server always offers; mids
 * 0, 1 and 2 carry what we send (microphone, camera, screen, which this app doesn't share), and every other mid
 * someone else's track, named by `tracks`.
 *
 * Frames and state changes are handled on the main thread; PeerConnection work runs on one thread of its own.
 */
class CallMedia(
    private val context: Context,
    val call: String,
    private val sync: SyncEngine,
    private val myDevice: String,
    private val myAddr: () -> String?,
    private val onChange: () -> Unit,
    private val onRecording: (JsonObject) -> Unit,
    private val onClosed: (reason: String) -> Unit,
    private val onFailed: (message: String) -> Unit,
) {
    val sid: String = "a" + ByteArray(12).also { SecureRandom().nextBytes(it) }.joinToString("") { "%02x".format(it) }

    private val rtcThread = Executors.newSingleThreadExecutor { r -> Thread(r, "homewren-call-rtc") }
    private val rtc = rtcThread.asCoroutineDispatcher()
    private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + rtc)
    private val main = MainScope()

    private val egl: EglBase
    private val factory: PeerConnectionFactory
    private var pc: PeerConnection? = null
    @Volatile private var audio: AudioTrack? = null
    @Volatile private var camera: VideoTrack? = null
    private var cameraSource: VideoSource? = null
    private var capturer: CameraVideoCapturer? = null
    private var helper: SurfaceTextureHelper? = null
    @Volatile private var front = true
    @Volatile private var closed = false
    private val answering = Mutex()

    // Main thread only.
    private val remote = HashMap<String, MediaStreamTrack>()
    private var tracks: Map<String, TrackInfo> = emptyMap()
    private var roster: List<RosterEntry> = emptyList()
    private var speakers: List<String> = emptyList()
    var micOn = true
        private set
    var cameraOn = false
        private set
    private val connected = CompletableDeferred<Unit>()

    init {
        val (e, f) = Rtc.get(context)
        egl = e
        factory = f
    }

    val eglContext: EglBase.Context get() = egl.eglBaseContext

    /** Opens the microphone (and camera), joins the call's media and waits until it is connected. */
    suspend fun start(video: Boolean): String? {
        var warning: String? = null
        scope.within(SETUP_MS) {
            // No STUN or TURN, ever (§6.9): an empty ICE server list.
            pc = factory.createPeerConnection(IceGuard.rtcConfig(), observer) ?: throw IOException("couldn't set up the call's media")
            audio = runCatching { factory.createAudioTrack("mic", factory.createAudioSource(MediaConstraints())) }.getOrNull()
            if (audio == null) warning = "Couldn't use the microphone. Check the app's permissions."
            if (video && !openCamera()) warning = "Couldn't use the camera."
        } ?: throw IOException("this phone's sound or camera didn't start; try again, or restart the phone")
        cameraOn = camera != null
        if (!join()) throw IOException("calls need a live connection to your server")
        withTimeoutOrNull(CONNECT_MS) { connected.await() } ?: throw IOException("your server didn't answer the call setup")
        sendMute()
        return warning
    }

    /** A `call.*` frame (or an error about this call) from the WebSocket. Main thread. */
    fun onFrame(f: JsonObject) {
        if (closed || f["call"]?.jsonPrimitive?.content != call || f["sid"]?.jsonPrimitive?.content != sid) return
        when (f["op"]?.jsonPrimitive?.content) {
            "call.offer" -> {
                f["tracks"]?.let { tracks = Hfcp.json.decodeFromJsonElement(trackMap, it) }
                val sdp = f["sdp"]?.jsonPrimitive?.content ?: return
                scope.launch {
                    runCatching { answer(sdp) }.onFailure { e -> main.launch { fail("The call's media failed: ${e.message}") } }
                }
                onChange()
            }
            "call.roster" -> {
                tracks = f["tracks"]?.let { Hfcp.json.decodeFromJsonElement(trackMap, it) }.orEmpty()
                roster = f["people"]?.let { Hfcp.json.decodeFromJsonElement(ListSerializer(RosterEntry.serializer()), it) }.orEmpty()
                onChange()
            }
            "call.speakers" -> {
                speakers = f["speakers"]?.let { Hfcp.json.decodeFromJsonElement(ListSerializer(String.serializer()), it) }.orEmpty()
                onChange()
            }
            "call.recording" -> onRecording(f)
            "call.closed" -> onClosed(f["reason"]?.jsonPrimitive?.content ?: "ended")
            "error" -> {
                val msg = (f["error"] as? JsonObject)?.get("message")?.jsonPrimitive?.content ?: "The call failed."
                fail(msg)
            }
        }
    }

    private fun fail(message: String) {
        if (!connected.isCompleted) connected.completeExceptionally(IOException(message)) else onFailed(message)
    }

    /** The WebSocket is back: re-attach (the server re-sends what we missed). */
    fun rejoin() {
        if (!closed) join()
    }

    /** `notices`: this app tells its person when the call is recorded (§6.9). */
    private fun join() = sync.sendCall(op("call.join") { put("notices", JsonArray(listOf(JsonPrimitive(Recordings.NOTICE)))) })

    /** Our person heard the tone and has the mark on screen: the server may record. */
    fun confirmRecording(id: String) {
        if (!closed) sync.sendCall(op("call.recording_ok") { put("id", id) })
    }

    /** One offer at a time: a second one, after the connection came back, waits until the first is answered. */
    private suspend fun answer(sdp: String): Unit = answering.withLock {
        val pc = pc ?: return
        pc.setRemote(SessionDescription(SessionDescription.Type.OFFER, sdp))
        for (t in pc.transceivers) {
            val mid = t.mid ?: continue
            val track: MediaStreamTrack? = when (mid) {
                "0" -> audio
                "1" -> camera
                "2" -> null
                else -> continue
            }
            if (t.direction != RtpTransceiver.RtpTransceiverDirection.SEND_ONLY) t.setDirection(RtpTransceiver.RtpTransceiverDirection.SEND_ONLY)
            if (t.sender.track() !== track) t.sender.setTrack(track, false)
        }
        val ans = pc.create()
        pc.setLocal(ans)
        val local = pc.localDescription?.description ?: ans.description
        sync.sendCall(op("call.answer") { put("sdp", local) })
    }

    private fun sender(mid: String) = pc?.transceivers?.firstOrNull { it.mid == mid }?.sender

    fun setMic(on: Boolean) {
        micOn = on
        audio?.setEnabled(on)
        sendMute()
        onChange()
    }

    /** Camera on or off; false if it couldn't be opened. */
    suspend fun setCamera(on: Boolean): Boolean {
        val ok = withContext(rtc) {
            if (on && camera == null) {
                if (!openCamera()) return@withContext false
                sender("1")?.setTrack(camera, false)
            } else if (!on && camera != null) {
                sender("1")?.setTrack(null, false)
                closeCamera()
            }
            true
        }
        cameraOn = camera != null
        sendMute()
        onChange()
        return ok
    }

    fun switchCamera() {
        val c = capturer ?: return
        c.switchCamera(object : CameraVideoCapturer.CameraSwitchHandler {
            override fun onCameraSwitchDone(isFront: Boolean) {
                front = isFront
                main.launch { onChange() }
            }

            override fun onCameraSwitchError(error: String?) {}
        })
    }

    private fun openCamera(): Boolean = runCatching {
        val e = Camera2Enumerator(context)
        val names = e.deviceNames
        val name = names.firstOrNull(e::isFrontFacing) ?: names.firstOrNull() ?: return false
        val cap = e.createCapturer(name, null) ?: return false
        val h = SurfaceTextureHelper.create("homewren-camera", egl.eglBaseContext)
        val src = factory.createVideoSource(false)
        cap.initialize(h, context.applicationContext, src.capturerObserver)
        cap.startCapture(1280, 720, 30)
        front = e.isFrontFacing(name)
        capturer = cap
        helper = h
        cameraSource = src
        camera = factory.createVideoTrack("camera", src)
        true
    }.getOrElse {
        closeCamera()
        false
    }

    private fun closeCamera() {
        runCatching { capturer?.stopCapture() }
        runCatching { capturer?.dispose() }
        runCatching { camera?.dispose() }
        runCatching { cameraSource?.dispose() }
        runCatching { helper?.dispose() }
        capturer = null
        camera = null
        cameraSource = null
        helper = null
    }

    private fun sendMute() {
        sync.sendCall(op("call.mute") { put("audio", audio != null && micOn); put("video", cameraOn); put("screen", false) })
    }

    /** Hangs up this device's media and frees everything. Safe to call twice. */
    fun close(tell: Boolean = true) {
        if (closed) return
        closed = true
        if (tell) sync.sendCall(op("call.leave"))
        if (!connected.isCompleted) connected.completeExceptionally(IOException("hung up"))
        main.cancel()
        scope.launch {
            runCatching { pc?.dispose() }
            pc = null
            closeCamera()
            runCatching { audio?.dispose() }
            audio = null
        }.invokeOnCompletion {
            scope.cancel()
            rtcThread.shutdown()
        }
    }

    // ---------------------------------------------------------------- what the screens draw

    /** Everyone in the call, this device first. */
    fun people(): List<Peer> {
        val out = ArrayList<Peer>()
        out += Peer(myDevice.ifEmpty { "local" }, local = true, addr = myAddr(), speaking = micOn && myDevice in speakers, micOn = audio != null && micOn,
            cameraOn = camera != null, video = camera, mirror = front)
        for (r in roster) {
            if (r.device == myDevice || !r.connected) continue
            val video = if (r.video) videoOf(r.device) else null
            out += Peer(r.device, local = false, addr = r.addr.ifEmpty { null }, speaking = r.device in speakers, micOn = r.audio,
                cameraOn = video != null, video = video, mirror = false)
        }
        return out
    }

    private fun videoOf(device: String): VideoTrack? {
        for ((mid, info) in tracks) {
            if (info.device != device || info.source != "camera") continue
            val t = remote[mid] as? VideoTrack ?: continue
            if (runCatching { t.state() == MediaStreamTrack.State.LIVE }.getOrDefault(false)) return t
        }
        return null
    }

    /** Dial-pad keys, to the bridge that carries this call (§10.11). */
    fun sendKeys(digits: String) {
        if (!closed) sync.sendCall(op("call.dtmf") { put("digits", digits) })
    }

    // ---------------------------------------------------------------- WebRTC plumbing

    private fun op(name: String, more: kotlinx.serialization.json.JsonObjectBuilder.() -> Unit = {}): JsonObject = buildJsonObject {
        put("op", name)
        put("call", call)
        put("sid", sid)
        more()
    }

    private val observer = object : PeerConnection.Observer {
        override fun onConnectionChange(state: PeerConnection.PeerConnectionState) {
            main.launch {
                when (state) {
                    PeerConnection.PeerConnectionState.CONNECTED -> connected.complete(Unit)
                    PeerConnection.PeerConnectionState.FAILED -> fail("The call's media couldn't reach your server.")
                    else -> {}
                }
            }
        }

        override fun onTrack(transceiver: RtpTransceiver) {
            val mid = transceiver.mid ?: return
            val track = transceiver.receiver.track() ?: return
            main.launch {
                remote[mid] = track
                onChange()
            }
        }

        override fun onSignalingChange(state: PeerConnection.SignalingState) {}
        override fun onIceConnectionChange(state: PeerConnection.IceConnectionState) {}
        override fun onIceConnectionReceivingChange(receiving: Boolean) {}
        override fun onIceGatheringChange(state: PeerConnection.IceGatheringState) {}
        override fun onIceCandidate(candidate: IceCandidate) {} // the server is ICE-lite: it learns our address from our checks
        override fun onIceCandidatesRemoved(candidates: Array<out IceCandidate>) {}
        override fun onAddStream(stream: MediaStream) {}
        override fun onRemoveStream(stream: MediaStream) {}
        override fun onDataChannel(channel: DataChannel) {}
        override fun onRenegotiationNeeded() {} // the server always offers
        override fun onAddTrack(receiver: RtpReceiver, streams: Array<out MediaStream>) {}
    }

    private companion object {
        const val SETUP_MS = 20_000L

        /** Longer than the 20 seconds the server gives an answer, so that one given late still has time to connect. */
        const val CONNECT_MS = 30_000L
        val trackMap = MapSerializer(String.serializer(), TrackInfo.serializer())

        suspend fun PeerConnection.setRemote(sdp: SessionDescription) = suspendCancellableCoroutine { c ->
            setRemoteDescription(object : SdpAdapter() {
                override fun onSetSuccess() = c.resume(Unit)
                override fun onSetFailure(error: String?) = c.resumeWithException(IOException(error ?: "bad offer"))
            }, sdp)
        }

        suspend fun PeerConnection.setLocal(sdp: SessionDescription) = suspendCancellableCoroutine { c ->
            setLocalDescription(object : SdpAdapter() {
                override fun onSetSuccess() = c.resume(Unit)
                override fun onSetFailure(error: String?) = c.resumeWithException(IOException(error ?: "bad answer"))
            }, sdp)
        }

        suspend fun PeerConnection.create(): SessionDescription = suspendCancellableCoroutine { c ->
            createAnswer(object : SdpAdapter() {
                override fun onCreateSuccess(sdp: SessionDescription) = c.resume(sdp)
                override fun onCreateFailure(error: String?) = c.resumeWithException(IOException(error ?: "no answer"))
            }, MediaConstraints())
        }
    }

    private open class SdpAdapter : SdpObserver {
        override fun onCreateSuccess(sdp: SessionDescription) {}
        override fun onSetSuccess() {}
        override fun onCreateFailure(error: String?) {}
        override fun onSetFailure(error: String?) {}
    }
}
