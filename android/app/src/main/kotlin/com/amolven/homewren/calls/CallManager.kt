package com.amolven.homewren.calls

import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.PowerManager
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.CallJoin
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.calls.Recordings
import com.amolven.homewren.session.Chat
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive
import org.webrtc.EglBase

/**
 * Calls on this device (§6.9; the web client's `call.ts` is the model). One call at a time:
 *
 *     Idle → Incoming (someone else's call rings here) → Connecting → Live
 *     Idle → Connecting (we start one) → Outgoing (ringing until someone else joins) → Live
 *
 * Signalling is plain HFCP: the store's call list (from `/sync`, `call.*` events and `GET …/call`) says what rings;
 * media goes through the HFCP server itself ([CallMedia]: one PeerConnection, no STUN or TURN, negotiated on the HFCP
 * WebSocket). Everything here runs on the main thread, which is also the store's.
 */
class CallManager(private val context: Context, private val chat: Chat) {
    enum class Phase { Idle, Incoming, Connecting, Outgoing, Live }

    data class State(
        val phase: Phase = Phase.Idle,
        val call: Call? = null,
        val conv: String = "",
        val kind: String = "audio",
        /** When the call became live here (for the clock). */
        val since: Long = 0,
        /** Something that went wrong but didn't end the call (no microphone, no camera). */
        val warning: String? = null,
        /** Why the last call ended, shown briefly ("No answer", "Couldn't connect: …"). */
        val outcome: String? = null,
        /** Who the call that just ended was with, for the "Call ended · 2:14" moment. */
        val outcomeTitle: String? = null,
        /** The chat and kind of the call that just ended, for "Call again" and "Message". */
        val outcomeConv: String? = null,
        val outcomeKind: String = "audio",
        /** The call that just ended went through a bridge: voice only, over this line (§10.11). */
        val outcomeLine: String? = null,
        /** Dial-pad keys pressed in this call. */
        val keys: String = "",
        /** The call is being recorded, by whom: shown until the server says it's over, also while we're offline (§6.9). */
        val recording: Recordings.Mark? = null,
        /** Why the last recording ended, for a moment. */
        val recordingNote: String? = null,
        /** Asked to record; everyone is being told. */
        val recordingBusy: Boolean = false,
    ) {
        val active: Boolean get() = phase == Phase.Connecting || phase == Phase.Outgoing || phase == Phase.Live
    }

    private val main = MainScope()
    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state

    /** Changes whenever the call's media does (people, tracks, speaking, audio devices). */
    private val _roomVersion = MutableStateFlow(0L)
    val roomVersion: StateFlow<Long> = _roomVersion

    /** The call's media session on this device, while in a call. */
    private var media: CallMedia? = null

    /** Which call the app is in or getting into. Work begun for an earlier one stops when it sees that. */
    private var attempt = 0
    private val audio = AudioRouter(context) { main.launch { bump() } }

    /** The EGL context the video views draw with (set up with the first call). */
    val eglContext: EglBase.Context? get() = media?.eglContext ?: Rtc.eglContext

    val ringer = Ringer(context)
    private val dismissed = HashSet<String>()

    /**
     * Do not disturb (§6.12): a call that would ring here, shown instead as a banner in the app with Join; no ringing,
     * no full-screen screen. Also for calls whose push said `quiet`.
     */
    private val _quietCall = MutableStateFlow<Call?>(null)
    val quietCall: StateFlow<Call?> = _quietCall
    private val quietPushed = HashSet<String>()

    /** A call push said `quiet: true`: don't ring for that call. */
    fun quietPush(callId: String) {
        quietPushed += callId
    }

    /** The banner's close: the call stays in its chat's Join bar. */
    fun dismissQuiet() {
        _quietCall.value?.let { dismissed += it.id }
        _quietCall.value = null
    }
    private val firstSeen = HashMap<String, Long>()
    private var ringTimeout: Job? = null
    private var hangUpLater: Job? = null
    private var proximity: PowerManager.WakeLock? = null

    private val store get() = chat.store

    /** Whether the server offers calls (discovery lists the Calls profile). */
    fun available(): Boolean = store.discovery?.has(Calls.PROFILE) == true

    private fun set(s: State) {
        _state.value = s
        updateProximity()
    }

    private fun bump() {
        _roomVersion.value = _roomVersion.value + 1
        updateProximity()
    }

    // ---------------------------------------------------------------- ringing

    /**
     * Looks at the store's calls after every batch of events (and after `/sync`, the cache, `GET …/call`): starts
     * ringing for a call that should ring here, stops when the ringing one shouldn't any more (answered or declined on
     * another of our devices, ended, timed out), and follows the call we're in.
     */
    fun evaluate() {
        if (store.me == null) return
        val now = store.serverNow() // the calls' own times are the server's
        for (c in store.calls()) firstSeen.getOrPut(c.id) { now }
        val s = _state.value
        when (s.phase) {
            Phase.Incoming -> {
                val cur = s.call ?: return stopRinging()
                val latest = store.call(cur.conv)?.takeIf { it.id == cur.id }
                if (latest == null || !Calls.keepsRinging(latest, store::isMe)) {
                    dismissed += cur.id
                    stopRinging()
                } else if (latest != cur) {
                    set(s.copy(call = latest))
                }
            }
            Phase.Connecting, Phase.Outgoing, Phase.Live -> {
                val latest = s.call?.let { c -> store.call(c.conv)?.takeIf { it.id == c.id } } ?: return
                if (latest != s.call) set(s.copy(call = latest))
                if (s.phase == Phase.Outgoing && latest.state == "active") goLive()
            }
            Phase.Idle -> {}
        }
        if (_state.value.phase != Phase.Idle) {
            _quietCall.value = null
            return
        }
        val target = Calls.ringTarget(store.calls(), store::isMe, now, dismissed)
        if (target != null && (store.quiet() || target.id in quietPushed)) {
            _quietCall.value = target
            return
        }
        _quietCall.value = null
        target?.let { ring(it, now) }
    }

    /** `call.*` events as they're applied: a call we're in or ringing for that ended. */
    fun onCallEvent(event: Event) {
        if (event.type != "call.ended") return
        val c = runCatching { Hfcp.json.decodeFromJsonElement(Call.serializer(), event.data) }.getOrNull() ?: return
        val s = _state.value
        if (s.call?.id != c.id) return
        when (s.phase) {
            Phase.Incoming -> {
                dismissed += c.id
                stopRinging()
            }
            Phase.Connecting, Phase.Outgoing, Phase.Live -> {
                val mine = s.phase != Phase.Live && store.isMe(c.by)
                hangUp(tell = false, outcome = endedWords(c, s.phase))
                // Nobody answered: offer to leave a message (§6.9).
                if (mine && c.takesVoicemail && (c.endReason == "missed" || c.endReason == "declined")) chat.voicemail.offer(c)
            }
            Phase.Idle -> {}
        }
    }

    private fun endedWords(c: Call, phase: Phase): String = when {
        // Busy, no answer, a number that isn't in service: the bridge's words (§10.11).
        phase != Phase.Live && Phone.failure(c) != null -> Phone.failure(c)!!.removeSuffix(".")
        c.transfer?.state == "sent" || c.transfer?.state == "done" -> "Passed to ${store.personName(c.transfer!!.to)}"
        phase == Phase.Outgoing && c.endReason == "declined" -> "Declined"
        phase == Phase.Outgoing && c.endReason == "missed" -> "No answer"
        c.endReason == "failed" -> "The call failed"
        else -> "Call ended"
    }

    private fun ring(c: Call, now: Long) {
        chat.voicemail.callTookOver()
        set(State(Phase.Incoming, c, c.conv, c.kind))
        ringer.showIncoming(chat, c)
        ringTimeout?.cancel()
        val deadline = Calls.ringDeadline(c, firstSeen[c.id] ?: now)
        ringTimeout = main.launch {
            delay((deadline - store.serverNow()).coerceAtLeast(0))
            if (_state.value.phase == Phase.Incoming && _state.value.call?.id == c.id) {
                dismissed += c.id
                stopRinging()
            }
        }
        noteFullScreenIntent()
        // On screen already: show the incoming call at once (the full-screen intent only does that when locked).
        if (chat.foreground) runCatching { context.startActivity(CallActivity.intent(context).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
    }

    private fun stopRinging() {
        ringTimeout?.cancel()
        ringer.cancelIncoming()
        if (_state.value.phase == Phase.Incoming) set(State())
    }

    /** Android 14 keeps full-screen notifications for calling apps; remember to offer the setting. */
    private fun noteFullScreenIntent() {
        if (Build.VERSION.SDK_INT >= 34 && !context.getSystemService(NotificationManager::class.java).canUseFullScreenIntent()) {
            chat.settings.fullScreenPromptDue = true
        }
    }

    // ---------------------------------------------------------------- starting, answering, leaving

    /**
     * Starts a call in [conv] (or joins the one in progress there: its kind wins). [line]: which line a call through
     * a bridge goes over; null takes the one used last in that chat.
     */
    fun start(conv: String, kind: String, line: String? = null) {
        if (_state.value.active) return
        if (_state.value.phase == Phase.Incoming) stopRinging()
        val api = chat.session?.api ?: return
        chat.voicemail.callTookOver()
        set(State(Phase.Connecting, null, conv, kind))
        CallService.start(context)
        noteFullScreenIntent()
        val mine = ++attempt
        main.launch {
            var joined: CallJoin? = null
            try {
                val j = api.startCall(conv, kind, line)
                joined = j
                dismissed += j.call.id
                if (mine != attempt) return@launch leave(j.call.id) // hung up before the server had answered
                set(_state.value.copy(call = j.call, kind = j.call.kind))
                connect(j, video = j.call.video, mine)
                // Events may have come meanwhile: the call may be over, or its newest state known.
                val now = _state.value.call
                if (_state.value.phase != Phase.Connecting || now?.id != j.call.id) return@launch
                if (now.bridged) {
                    // The far side's state is the server's to say, and the bridge plays the ringing itself.
                    if (now.state == "active") goLive() else set(_state.value.copy(phase = Phase.Outgoing))
                } else if (now.state == "active" || others() > 0) {
                    goLive()
                } else {
                    set(_state.value.copy(phase = Phase.Outgoing))
                    ringer.startRingback()
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (mine == attempt) failed(joined?.call?.id, e)
            }
        }
    }

    /** Answers the call ringing here, or joins / rejoins [call] (the chat's "Join" bar). */
    fun join(call: Call, video: Boolean) {
        if (_state.value.active) return
        val api = chat.session?.api ?: return
        dismissed += call.id
        ringTimeout?.cancel()
        ringer.cancelIncoming()
        chat.voicemail.callTookOver()
        set(State(Phase.Connecting, call, call.conv, call.kind))
        CallService.start(context)
        val mine = ++attempt
        main.launch {
            try {
                val j = api.joinCall(call.id)
                if (mine != attempt) return@launch leave(call.id) // hung up meanwhile, and the server may have seen that first
                set(_state.value.copy(call = j.call))
                connect(j, video, mine)
                if (mine == attempt) goLive()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (mine == attempt) failed(call.id, e)
            }
        }
    }

    /** Declines the call ringing here (`POST /calls/{id}/decline`). */
    fun decline() {
        val c = _state.value.call ?: return stopRinging()
        if (_state.value.phase != Phase.Incoming) return
        dismissed += c.id
        stopRinging()
        val api = chat.session?.api ?: return
        main.launch { runCatching { api.declineCall(c.id) } }
    }

    /** Leaves the call: `POST /calls/{id}/leave` (unless it already ended), then disconnects. */
    fun hangUp(tell: Boolean = true, outcome: String? = null) {
        val s = _state.value
        if (s.phase == Phase.Incoming) return decline()
        val id = s.call?.id
        if (tell && id != null) leave(id)
        teardown()
        // A live call that ends (either side hangs up) says so for a moment, with how long it lasted.
        val ended = outcome ?: "Call ended".takeIf { s.phase == Phase.Live }
        val words = if (ended == "Call ended" && s.phase == Phase.Live && s.since > 0) "Call ended · ${Calls.clock(System.currentTimeMillis() - s.since)}" else ended
        set(over(s, words))
    }

    /** They aren't answering: hangs up and records a message instead (§6.9). */
    fun leaveMessage() {
        val c = _state.value.call ?: return
        if (_state.value.phase != Phase.Outgoing || !c.takesVoicemail) return
        hangUp()
        clearOutcome()
        chat.voicemail.begin(c)
    }

    /** Ends the call for everyone (the caller, or an owner of a group). */
    fun endForEveryone() {
        val id = _state.value.call?.id ?: return hangUp()
        val api = chat.session?.api
        if (api != null) main.launch(NonCancellable) { runCatching { api.endCall(id) } }
        hangUp(tell = false, outcome = "Ended for everyone")
    }

    /** [s] is over: [words] say how, with who it was, "Call again" and "Message". */
    private fun over(s: State, words: String?) =
        State(outcome = words, outcomeTitle = store.entry(s.conv)?.let(store::title), outcomeConv = s.conv.ifEmpty { null }, outcomeKind = s.kind, outcomeLine = s.call?.line?.id)

    /** Connecting failed after the server made (or let us join) the call: leave on the server too. */
    private fun failed(id: String?, e: Exception) {
        if (id != null) leave(id)
        val s = _state.value
        teardown()
        set(over(s, "Couldn't connect the call: ${e.userMessage(chat.saved?.host ?: "the server")}"))
    }

    private fun leave(id: String) {
        val api = chat.session?.api ?: return
        main.launch(NonCancellable) { runCatching { api.leaveCall(id) } }
    }

    /** Signing out: drop everything without telling the server. */
    fun shutdown() {
        teardown()
        ringTimeout?.cancel()
        ringer.cancelIncoming()
        dismissed.clear()
        firstSeen.clear()
        set(State())
    }

    /** Forgets [State.outcome] once it was shown. */
    fun clearOutcome() {
        val s = _state.value
        if (s.phase == Phase.Idle && s.outcome != null) set(State())
    }

    private fun goLive() {
        ringer.stopRingback()
        val s = _state.value
        set(s.copy(phase = Phase.Live, since = if (s.since > 0) s.since else System.currentTimeMillis()))
    }

    private fun teardown(tell: Boolean = true) {
        attempt++
        ringer.stopRingback()
        hangUpLater?.cancel()
        val m = media
        media = null
        m?.close(tell)
        audio.stop()
        CallService.stop(context)
        bump()
    }

    // ---------------------------------------------------------------- media

    private suspend fun connect(j: CallJoin, video: Boolean, mine: Int) {
        if (j.media.v < 2) throw java.io.IOException("this server uses an older kind of calls; update the server")
        val sync = chat.session?.sync ?: throw java.io.IOException("not signed in")
        // The library is large, and asks Android's sound and picture services: not something the screen can wait for.
        withContext(Dispatchers.Default) { Rtc.get(context) }
        if (mine != attempt) return
        val m = CallMedia(
            context, j.call.id, sync, store.deviceId, { store.me?.addr },
            onChange = { onMedia() },
            onRecording = { f -> onRecording(f) },
            onClosed = { reason -> onClosed(reason) },
            onFailed = { message -> if (media != null) hangUp(tell = false, outcome = "Disconnected: $message") },
        )
        media = m
        sync.callFrames = { f -> media?.onFrame(f) }
        sync.onLive = { media?.rejoin() }
        // Voice calls start on the earpiece (held to the ear); video calls on the speaker. Headsets win either way.
        audio.start(video)
        val warning = m.start(video)
        if (media !== m) return
        if (warning != null) set(_state.value.copy(warning = warning))
        bump()
    }

    /** The media changed: people came or went, tracks, speaking. */
    private fun onMedia() {
        // Through a bridge, its own device is in the session before anyone answers, and comes and goes when a call is
        // passed on: the server's call state decides (§10.11).
        if (_state.value.call?.bridged == true) {
            bump()
            return
        }
        // Our own other devices joining doesn't mean anyone answered.
        if (_state.value.phase == Phase.Outgoing && others() > 0) goLive()
        // A direct call is over once the other person is gone (our own other devices may still be there).
        val direct = store.entry(_state.value.conv)?.isGroup == false
        if (direct && _state.value.phase == Phase.Live && others() == 0) {
            val m = media
            hangUpLater?.cancel()
            hangUpLater = main.launch {
                delay(1_500)
                if (media === m && others() == 0) hangUp(outcome = "Call ended")
            }
        }
        bump()
    }

    /** The server closed this device's media session (§6.9 `call.closed`). */
    private fun onClosed(reason: String) {
        if (media == null) return
        when (reason) {
            // The `call.ended` event says why; it may come just after.
            "ended" -> main.launch {
                val id = _state.value.call?.id
                if (_state.value.phase == Phase.Outgoing) delay(700)
                if (id != null && _state.value.call?.id == id) hangUp(tell = false, outcome = _state.value.call?.let { endedWords(it, _state.value.phase) } ?: "Call ended")
            }
            "removed" -> hangUp(tell = false, outcome = "You're no longer in this chat")
            "limit" -> hangUp(tell = false, outcome = "The call is full")
            else -> hangUp(tell = false, outcome = "Disconnected")
        }
    }

    /** Everyone in the call as members: this device first. */
    fun people(): List<Pair<Peer, Calls.Who>> =
        media?.people().orEmpty().map { p -> p to Calls.Who(p.identity, p.addr, p.local) }

    private fun others(): Int = Calls.others(people().map { it.second }, store::isMe)

    /** Whether our microphone is on (true when not in a call, so nothing shows as muted). */
    fun micOn(): Boolean = media?.micOn != false

    /** Whether our camera is on. */
    fun cameraOn(): Boolean = media?.cameraOn == true

    /** Whether anyone's camera is on (picture-in-picture is for video calls). */
    fun anyVideo(): Boolean = people().any { it.first.cameraOn }

    // ---------------------------------------------------------------- being recorded (§6.9)

    private var told = ""
    private var telling: Job? = null
    private var noteGone: Job? = null

    /**
     * `call.recording`. The server records nothing until this device confirms, so confirming is a promise: the tone
     * was played and the mark is up (call screen, mini bar and the ongoing call's notification all follow [state]).
     * Not confirmed, the server asks again every two seconds.
     */
    private fun onRecording(f: JsonObject) {
        fun text(k: String) = f[k]?.jsonPrimitive?.contentOrNull
        val id = text("id") ?: return
        val s = _state.value
        if (text("state") == "off") {
            if (s.recording?.id != id) return
            telling?.cancel()
            set(s.copy(recording = null, recordingNote = Recordings.ended(text("reason"), text("who"), store::isMe, store::personName)))
            ringer.recordingEndTone()
            noteGone?.cancel()
            noteGone = main.launch {
                delay(8_000)
                set(_state.value.copy(recordingNote = null))
            }
            return
        }
        if (s.recording?.id != id) set(s.copy(recording = Recordings.Mark(id, text("by").orEmpty()), recordingNote = null))
        val m = media ?: return
        if (told == id) return m.confirmRecording(id)
        if (telling?.isActive == true) return
        telling = main.launch {
            if (!ringer.recordingTone()) return@launch
            told = id
            if (media === m && _state.value.recording?.id == id) m.confirmRecording(id)
        }
    }

    /** Whether to offer to record this call. */
    fun canRecord(): Boolean = _state.value.phase == Phase.Live && Recordings.mayRecord(store.discovery?.calls?.recording, _state.value.call, store::isMe)

    /** Records the call, or stops (anyone in it may). */
    fun toggleRecording() {
        val s = _state.value
        val id = s.call?.id ?: return
        val api = chat.session?.api ?: return
        if (s.recordingBusy) return
        val stop = s.recording != null
        set(s.copy(recordingBusy = !stop, warning = null))
        main.launch {
            val e = runCatching { if (stop) api.stopRecording(id) else api.startRecording(id) }.exceptionOrNull()
            if (_state.value.call?.id != id) return@launch
            set(_state.value.copy(recordingBusy = false, warning = e?.userMessage(chat.saved?.host ?: "the server") ?: _state.value.warning))
        }
    }

    // ---------------------------------------------------------------- calls through a bridge (§10.11)

    /** Presses a dial-pad key in the call. */
    fun pressKey(key: String) {
        val m = media ?: return
        val s = _state.value
        if (s.call?.bridged != true) return
        m.sendKeys(key)
        set(s.copy(keys = (s.keys + key).takeLast(64)))
    }

    /** Passes the call to [to]: `now`, or `ask` first with the caller on hold. [onError] gets why it couldn't. */
    fun transfer(to: String, mode: String, onError: (String) -> Unit) = onCall(onError) { id ->
        val c = chat.session!!.api.transferCall(id, to, mode)
        if (_state.value.call?.id == id && !c.ended) set(_state.value.copy(call = c))
    }

    /** Asked and agreed: hands the call over. */
    fun completeTransfer(onError: (String) -> Unit) = onCall(onError) { id -> chat.session!!.api.completeTransfer(id) }

    /** Takes the caller back. */
    fun cancelTransfer(onError: (String) -> Unit) = onCall(onError) { id -> chat.session!!.api.cancelTransfer(id) }

    private fun onCall(onError: (String) -> Unit, block: suspend (String) -> Unit) {
        val id = _state.value.call?.id ?: return
        if (chat.session == null) return
        main.launch {
            try {
                block(id)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                onError(e.userMessage(chat.saved?.host ?: "the server"))
            }
        }
    }

    // ---------------------------------------------------------------- controls

    fun toggleMic() {
        val m = media ?: return
        m.setMic(!m.micOn)
        bump()
    }

    fun toggleCamera() {
        val m = media ?: return
        main.launch {
            val on = !m.cameraOn
            if (!m.setCamera(on)) set(_state.value.copy(warning = "Couldn't use the camera."))
            // Turning the camera on in a voice call: the speaker, unless a headset is in.
            if (on && m.cameraOn) audio.preferSpeakerOverEarpiece()
            CallService.refresh(context)
            bump()
        }
    }

    fun switchCamera() {
        media?.switchCamera()
        main.launch {
            delay(300)
            bump()
        }
    }

    fun audioDevices(): List<AudioDevice> = if (media != null) audio.available else emptyList()

    fun selectedAudio(): AudioDevice? = audio.selected

    fun selectAudio(device: AudioDevice) {
        audio.select(device)
        bump()
    }

    // ---------------------------------------------------------------- proximity

    /** In a voice call on the earpiece, the screen goes off when held to the ear. */
    private fun updateProximity() {
        val s = _state.value
        val want = s.active && !cameraOn() && selectedAudio() is AudioDevice.Earpiece
        val pm = context.getSystemService(PowerManager::class.java) ?: return
        if (want && proximity == null && pm.isWakeLockLevelSupported(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK)) {
            proximity = pm.newWakeLock(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK, "homewren:call-proximity").apply {
                setReferenceCounted(false)
                acquire(4 * 60 * 60 * 1000L)
            }
        } else if (!want && proximity != null) {
            runCatching { proximity?.release(PowerManager.RELEASE_FLAG_WAIT_FOR_NO_PROXIMITY) }
            proximity = null
        }
    }

    /** Asks the server whether [conv] has a call in progress (on opening a chat). */
    fun check(conv: String) {
        if (!available() || store.call(conv) != null) return
        val api = chat.session?.api ?: return
        main.launch {
            val c = runCatching { withContext(Dispatchers.IO) { api.currentCall(conv) } }.getOrElse { return@launch }
            store.setCall(conv, c)
            evaluate()
        }
    }
}
