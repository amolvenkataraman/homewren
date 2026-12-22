package com.amolven.hcp.core.calls

import com.amolven.hcp.core.api.Call

/**
 * What a call recording says to people (§6.9, Recording). The web client's `recording.ts` has the same words.
 */
object Recordings {
    /** What this app promises in `call.join`: its person hears a tone and sees the mark. */
    const val NOTICE = "recording"

    /** The recording this device is showing. */
    data class Mark(val id: String, val by: String)

    /** Whether to offer the button; the server decides again when it's pressed. */
    fun mayRecord(policy: String?, call: Call?, isMe: (String) -> Boolean): Boolean =
        call?.state == "active" && (policy == "anyone" || (policy == "starter" && isMe(call.by)))

    private fun who(addr: String, isMe: (String) -> Boolean, nameOf: (String) -> String) = if (isMe(addr)) "you" else nameOf(addr)

    /** "started by you", after the word "Recording". */
    fun startedBy(addr: String, isMe: (String) -> Boolean, nameOf: (String) -> String) = "started by ${who(addr, isMe, nameOf)}"

    /** Before joining, or null when it isn't recorded. */
    fun before(call: Call, isMe: (String) -> Boolean, nameOf: (String) -> String): String? =
        call.recording?.let { "Being recorded by ${who(it.by, isMe, nameOf)}" }

    /** Why the recording is over; null when the call itself ended, which says it. */
    fun ended(reason: String?, who: String?, isMe: (String) -> Boolean, nameOf: (String) -> String): String? {
        val me = who != null && isMe(who)
        val them = who?.let(nameOf) ?: "Someone"
        return when (reason) {
            "ended" -> null
            "stopped" -> "${if (me) "You" else them} stopped the recording"
            "unsupported" -> if (me) "Recording stopped: another app of yours can’t show that a call is recorded" else "Recording stopped: $them’s app can’t show that a call is recorded"
            "unconfirmed" -> if (me) "Not recording: another device of yours didn’t confirm" else "Not recording: $them may not have been told"
            "max_length" -> "Recording stopped: it reached the longest length"
            "quota" -> "Recording stopped: no room left for this person’s files"
            "disk" -> "Recording stopped: the server’s disk is nearly full"
            "codec" -> "Recording stopped: this phone call’s sound can’t be recorded"
            "transfer" -> "Recording stopped: the call is being passed on"
            else -> "Recording stopped because of a problem"
        }
    }
}
