package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import com.amolven.homewren.calls.VoicemailRecorder
import com.amolven.homewren.calls.VoicemailRecorder.Phase
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.core.calls.Voicemails
import com.amolven.homewren.session.Chat
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

/** Leaving a message (§6.9): the offer, the recorder, and listening to it before it goes. */
@Composable
fun VoicemailDialog(chat: Chat) {
    val v = chat.voicemail
    val s by v.state.collectAsState()
    val call = s.call ?: return
    if (s.phase == Phase.Idle) return
    val name = chat.store.entry(call.conv)?.let(chat.store::title) ?: "them"
    val starter = rememberCallStarter(chat)
    // The microphone is on only while this shows: it starts here, and stops when the app leaves the screen.
    LaunchedEffect(s.phase) { if (s.phase == Phase.Ready) v.record() }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { v.finish() }
    val dismiss = { if (s.phase == Phase.Recording) v.finish() else if (s.phase != Phase.Review) v.cancel() }
    CompositionLocalProvider(LocalVoicePlayer provides chat.voicePlayer) {
        VoicemailLayout(
            s, name, onDismiss = dismiss, onStart = { starter.leaveMessage(call) }, onStop = v::finish, onCancel = v::cancel, onSend = v::send,
            player = { VoiceMessageRow(v.preview, s.seconds.toInt(), true, Nilaya.colors.fg, false) },
        )
    }
}

@Composable
internal fun VoicemailLayout(
    s: VoicemailRecorder.State,
    name: String,
    onDismiss: () -> Unit = {},
    onStart: () -> Unit = {},
    onStop: () -> Unit = {},
    onCancel: () -> Unit = {},
    onSend: () -> Unit = {},
    player: @Composable () -> Unit = {},
) {
    val title = when (s.phase) {
        Phase.Offer -> if (s.call?.endReason == "declined") "$name declined the call" else "$name didn’t answer"
        Phase.Review -> "Your message for $name"
        else -> "Recording your message"
    }
    NDialog(onDismiss = onDismiss, title = title) {
        s.note?.let { NMeta(it) }
        when (s.phase) {
            Phase.Offer -> {
                if (s.note == null) NMeta("Leave a voice message, up to 3 minutes. You can listen to it before it goes.")
                NButtonRow {
                    NButton("Not now", onClick = onCancel, style = NButtonStyle.Secondary)
                    NButton(if (s.note == null) "Leave a message" else "Try again", onClick = onStart, icon = NIcons.Mic)
                }
            }
            Phase.Review -> {
                Box(Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(Nilaya.colors.surface2)) { player() }
                NButtonRow {
                    NButton("Discard", onClick = onCancel, style = NButtonStyle.Text)
                    NButton("Redo", onClick = onStart, style = NButtonStyle.Secondary)
                    NButton("Send", onClick = onSend)
                }
            }
            else -> {
                Row(
                    modifier = Modifier.fillMaxWidth().semantics(mergeDescendants = true) { contentDescription = "Recording, ${s.seconds.toInt()} seconds" },
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Box(Modifier.size(12.dp).clip(CircleShape).background(Nilaya.colors.danger))
                    NText(Phone.length(s.seconds.toInt()), style = Nilaya.type.headline)
                    Row(Modifier.weight(1f).height(32.dp), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                        val bars = List(VoicemailRecorder.BARS - s.levels.size) { 0f } + s.levels
                        bars.forEach { Box(Modifier.width(3.dp).height((2 + it * 30).dp).clip(CircleShape).background(Nilaya.colors.accent)) }
                    }
                    NMeta(Phone.length(Voicemails.MAX_SECONDS))
                }
                NButtonRow {
                    NButton("Cancel", onClick = onCancel, style = NButtonStyle.Secondary)
                    NButton("Stop", onClick = onStop)
                }
            }
        }
    }
}
