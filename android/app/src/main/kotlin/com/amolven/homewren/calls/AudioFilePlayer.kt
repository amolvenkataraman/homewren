package com.amolven.homewren.calls

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.MediaPlayer
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.session.Reach
import com.amolven.homewren.ui.VoicePlayer
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.Request
import java.io.File
import java.io.IOException

/**
 * Plays voicemail and other audio files. The file is fetched over the app's own checked connection ([Reach], so the
 * host allowlist and TLS rules hold, and the server is reached at home too; Android's player would make its own connection) into the app's private cache, and
 * deleted when another one is loaded. Nothing plays while [inCall]. Runs on the main thread.
 */
class AudioFilePlayer(private val context: Context, private val inCall: () -> Boolean) : VoicePlayer {
    private val main = MainScope()
    override val now = MutableStateFlow(VoicePlayer.Now())
    private var player: MediaPlayer? = null
    private var loading: Job? = null
    private var ticks: Job? = null
    /** A recording made here and not sent yet: its file, by the id it's played under. */
    private var own: Pair<String, File>? = null
    private val dir get() = File(context.cacheDir, "voice")
    private val manager get() = context.getSystemService(AudioManager::class.java)
    private val focus by lazy {
        AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT).setAudioAttributes(ATTRIBUTES)
            .setOnAudioFocusChangeListener({ change -> if (change < 0) pause() }).build()
    }

    override fun toggle(file: FileRef) {
        if (inCall()) return
        val p = player
        if (now.value.id == file.id && p != null) {
            if (p.isPlaying) pause() else play(p)
            return
        }
        load(file)
    }

    /** The file to play for [id], already on the phone (null: none any more). */
    fun local(id: String, file: File?) {
        stop()
        own = file?.let { id to it }
    }

    /** Stops and forgets what is loaded. */
    fun stop() {
        release()
        now.value = VoicePlayer.Now()
    }

    override fun seek(file: FileRef, fraction: Float) {
        val p = player ?: return
        if (now.value.id != file.id) return
        p.seekTo((p.duration * fraction).toInt())
        now.value = now.value.copy(atMs = (p.duration * fraction).toLong())
    }

    private fun load(file: FileRef) {
        release()
        val here = own?.takeIf { it.first == file.id }?.second
        val url = if (here != null) "" else file.url ?: return
        now.value = VoicePlayer.Now(file.id, loading = true)
        loading = main.launch {
            try {
                val local = here ?: withContext(Dispatchers.IO) { fetch(url) }
                val p = MediaPlayer()
                player = p
                p.setAudioAttributes(ATTRIBUTES)
                p.setDataSource(local.path)
                withContext(Dispatchers.IO) { p.prepare() }
                if (player !== p) return@launch
                p.setOnCompletionListener {
                    ticks?.cancel()
                    manager.abandonAudioFocusRequest(focus)
                    now.value = now.value.copy(playing = false, atMs = 0)
                }
                now.value = now.value.copy(loading = false, lengthMs = p.duration.toLong())
                play(p)
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                release()
                now.value = VoicePlayer.Now(file.id, error = true)
            }
        }
    }

    private fun fetch(url: String): File {
        dir.deleteRecursively()
        dir.mkdirs()
        val out = File(dir, "message")
        Reach.files.newCall(Request.Builder().url(url).build()).execute().use { r ->
            if (!r.isSuccessful) throw IOException("${r.code}")
            r.body!!.byteStream().use { from -> out.outputStream().use(from::copyTo) }
        }
        return out
    }

    private fun play(p: MediaPlayer) {
        if (inCall() || manager.requestAudioFocus(focus) != AudioManager.AUDIOFOCUS_REQUEST_GRANTED) return
        p.start()
        now.value = now.value.copy(playing = true, error = false)
        ticks?.cancel()
        ticks = main.launch {
            while (player === p && p.isPlaying) {
                if (inCall()) return@launch pause()
                now.value = now.value.copy(atMs = p.currentPosition.toLong())
                delay(100)
            }
        }
    }

    private fun pause() {
        ticks?.cancel()
        player?.takeIf { it.isPlaying }?.pause()
        manager.abandonAudioFocusRequest(focus)
        now.value = now.value.copy(playing = false)
    }

    private fun release() {
        loading?.cancel()
        ticks?.cancel()
        player?.release()
        player = null
        manager.abandonAudioFocusRequest(focus)
    }

    private companion object {
        val ATTRIBUTES: AudioAttributes = AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build()
    }
}
