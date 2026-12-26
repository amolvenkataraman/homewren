package com.amolven.homewren.core.calls

import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.state.Entry
import kotlin.math.log10
import kotlin.math.sqrt

/**
 * Leaving a voicemail after a call here wasn't answered (§6.9): the rules and the file, without a phone. The recording
 * is a WAV file, 16-bit PCM, 16 kHz, mono: the one format every browser, Android and iOS both plays and can write
 * without a codec, the same as the phone bridge's voicemail, and 5.8 MB for the longest message.
 */
object Voicemails {
    const val RATE = 16_000
    /** The longest message, in seconds. */
    const val MAX_SECONDS = 180

    /** The 44 bytes before [pcmBytes] bytes of samples. */
    fun wavHeader(pcmBytes: Int): ByteArray {
        val out = ByteArray(44)
        fun text(at: Int, s: String) = s.forEachIndexed { i, ch -> out[at + i] = ch.code.toByte() }
        fun int(at: Int, v: Int, bytes: Int) = repeat(bytes) { out[at + it] = (v ushr (8 * it)).toByte() }
        text(0, "RIFF"); int(4, 36 + pcmBytes, 4); text(8, "WAVEfmt ")
        int(16, 16, 4); int(20, 1, 2); int(22, 1, 2); int(24, RATE, 4); int(28, RATE * 2, 4); int(32, 2, 2); int(34, 16, 2)
        text(36, "data"); int(40, pcmBytes, 4)
        return out
    }

    /** How loud [n] samples are, 0 to 1, for the level bars (-50 dB and quieter is 0). */
    fun level(samples: ShortArray, n: Int): Float {
        if (n <= 0) return 0f
        var sum = 0.0
        for (i in 0 until n) sum += samples[i].toDouble() * samples[i]
        val rms = sqrt(sum / n) / 32768
        if (rms <= 0) return 0f
        return ((20 * log10(rms) + 50) / 50).toFloat().coerceIn(0f, 1f)
    }

    /** Does the call log row [m] offer to leave a message? My own unanswered call, nothing newer, none left yet. */
    fun offers(e: Entry, m: Message, isMe: (String) -> Boolean): Boolean {
        val c = m.call ?: return false
        return !m.deleted && c.takesVoicemail && isMe(c.by) && e.messages.none { it.n > m.n || it.voicemail?.call == c.id }
    }
}
