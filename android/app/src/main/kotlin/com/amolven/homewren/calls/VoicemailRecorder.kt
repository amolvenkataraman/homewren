package com.amolven.homewren.calls

import android.annotation.SuppressLint
import android.content.Context
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.Upload
import com.amolven.homewren.core.api.Voicemail
import com.amolven.homewren.core.calls.Voicemails
import com.amolven.homewren.session.Chat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.io.RawSource
import kotlinx.io.asSource
import java.io.File
import java.io.RandomAccessFile

/**
 * Leaves a message after a call here wasn't answered (§6.9): Offer → Recording → Review → sent as an ordinary audio
 * message marked as this call's voicemail. The microphone is on only in [Phase.Recording], which the dialog shows with
 * a running clock; the dialog starts it and stops it when it leaves the screen. Runs on the main thread.
 */
class VoicemailRecorder(private val context: Context, private val chat: Chat) {
    enum class Phase { Idle, Offer, Ready, Recording, Review }

    data class State(
        val phase: Phase = Phase.Idle,
        val call: Call? = null,
        val seconds: Float = 0f,
        /** The newest levels, 0 to 1, oldest first. */
        val levels: List<Float> = emptyList(),
        /** Something to know: "Three minutes is the longest", "Couldn't use the microphone". */
        val note: String? = null,
    )

    private val main = MainScope()
    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state
    private var file: File? = null
    /** The file the microphone is being written to; anything else, and its loop stops. */
    @Volatile private var capturing: File? = null
    private val dir = File(context.cacheDir, "voicemail-out")

    init {
        // Left by a run that was killed: sends of files don't outlive the app.
        CoroutineScope(Dispatchers.IO).launch { dir.deleteRecursively() }
    }

    /** Nobody answered [call]: the dialog, or the call's end screen, asks whether to leave a message. */
    fun offer(call: Call) {
        if (_state.value.phase == Phase.Idle) _state.value = State(Phase.Offer, call)
    }

    /** Record for [call] as soon as the dialog is on screen. */
    fun begin(call: Call) {
        stopRecording()
        dropFile()
        chat.voicePlayer.stop()
        _state.value = State(Phase.Ready, call)
    }

    /** Called by the dialog once it shows. The app has the microphone permission by now. */
    fun record() {
        val call = _state.value.call ?: return
        if (_state.value.phase != Phase.Ready || chat.callManager.state.value.phase != CallManager.Phase.Idle) return
        val out = dir.run { mkdirs(); File(this, "${System.nanoTime()}.wav") }
        file = out
        capturing = out
        _state.value = State(Phase.Recording, call)
        main.launch {
            val ok = runCatching { withContext(Dispatchers.IO) { capture(out) { seconds, level -> tick(seconds, level) } } }
            if (_state.value.phase != Phase.Recording || file !== out) return@launch
            val limit = _state.value.seconds >= Voicemails.MAX_SECONDS
            when {
                ok.isFailure || out.length() <= 44 -> {
                    dropFile()
                    _state.value = State(Phase.Offer, call, note = "Couldn’t use the microphone. Another app may be using it, or it’s turned off for Chat.")
                }
                else -> review(if (limit) "That’s the longest a message can be." else null)
            }
        }
    }

    private fun tick(seconds: Float, level: Float) {
        main.launch {
            val s = _state.value
            if (s.phase == Phase.Recording) _state.value = s.copy(seconds = seconds, levels = (s.levels + level).takeLast(BARS))
        }
    }

    /** Reads the microphone into [out] until cancelled or the longest message; leaves a complete WAV file. */
    @SuppressLint("MissingPermission")
    private suspend fun capture(out: File, onLevel: (Float, Float) -> Unit) {
        val min = AudioRecord.getMinBufferSize(Voicemails.RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT)
        val mic = AudioRecord(
            MediaRecorder.AudioSource.MIC, Voicemails.RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT, maxOf(min, Voicemails.RATE),
        )
        val samples = ShortArray(Voicemails.RATE / 10)
        val bytes = java.nio.ByteBuffer.allocate(samples.size * 2).order(java.nio.ByteOrder.LITTLE_ENDIAN)
        var total = 0
        try {
            check(mic.state == AudioRecord.STATE_INITIALIZED) { "no microphone" }
            RandomAccessFile(out, "rw").use { f ->
                f.write(Voicemails.wavHeader(0))
                mic.startRecording()
                check(mic.recordingState == AudioRecord.RECORDSTATE_RECORDING) { "the microphone didn't start" }
                try {
                    while (capturing === out && total < Voicemails.MAX_SECONDS * Voicemails.RATE) {
                        val n = mic.read(samples, 0, minOf(samples.size, Voicemails.MAX_SECONDS * Voicemails.RATE - total))
                        if (n <= 0) break
                        bytes.clear()
                        for (i in 0 until n) bytes.putShort(samples[i])
                        f.write(bytes.array(), 0, n * 2)
                        total += n
                        onLevel(total.toFloat() / Voicemails.RATE, Voicemails.level(samples, n))
                    }
                } finally {
                    mic.stop()
                    f.seek(0)
                    f.write(Voicemails.wavHeader(total * 2))
                }
            }
        } finally {
            mic.release()
        }
    }

    /** Stop, and listen to it. Also when the dialog leaves the screen. */
    fun finish() {
        if (_state.value.phase == Phase.Recording) capturing = null // the loop ends, and [record] goes on to the review
    }

    private fun review(note: String?) {
        val f = file ?: return
        val s = _state.value
        chat.voicePlayer.local(OWN, f)
        _state.value = s.copy(phase = Phase.Review, seconds = (f.length() - 44) / (2f * Voicemails.RATE), note = note)
    }

    /** What the player plays in review. */
    val preview: FileRef get() = FileRef(id = OWN, name = "Voicemail", durationMs = (_state.value.seconds * 1000).toLong())

    /** Sends it like any other audio file, retried until the server has it. */
    fun send() {
        val s = _state.value
        val f = file ?: return
        if (s.phase != Phase.Review || s.call == null) return
        val job = chat.session?.send(
            s.call.conv, "", upload = WavUpload(f), voicemail = Voicemail(s.call.id, s.seconds.toInt().coerceAtLeast(1)),
        ) ?: return
        file = null // the send reads it; it goes when the send is done
        job.invokeOnCompletion { main.launch { if (chat.store.conversations().none { e -> e.pending.any { (it.upload as? WavUpload)?.file == f } }) f.delete() } }
        chat.voicePlayer.local(OWN, null)
        _state.value = State()
    }

    /** Not now, Cancel, Discard, signing out: nothing is kept. */
    fun cancel() {
        stopRecording()
        dropFile()
        if (_state.value.phase == Phase.Review) chat.voicePlayer.local(OWN, null)
        _state.value = State()
    }

    /** Signing out: nothing stays on the phone, not even what was still being sent. */
    fun wipe() {
        cancel()
        CoroutineScope(Dispatchers.IO).launch { dir.deleteRecursively() }
    }

    /** A call starts or rings: a recording stops and stays to be sent; an offer goes. */
    fun callTookOver() {
        when (_state.value.phase) {
            Phase.Recording -> finish()
            Phase.Offer, Phase.Ready -> cancel()
            else -> {}
        }
    }

    private fun stopRecording() {
        capturing = null
        if (_state.value.phase == Phase.Recording) _state.value = State()
    }

    private fun dropFile() {
        file?.delete()
        file = null
    }

    private class WavUpload(val file: File) : Upload {
        override val name = "Voicemail.wav"
        override val mime = "audio/wav"
        override val size get() = file.length()
        override fun open(): RawSource = file.inputStream().asSource()
    }

    companion object {
        const val OWN = "own-voicemail"
        const val BARS = 30
    }
}
