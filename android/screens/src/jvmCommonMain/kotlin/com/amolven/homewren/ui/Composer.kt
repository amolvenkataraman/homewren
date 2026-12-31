package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import coil3.compose.AsyncImage
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NNotices
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

/** What the composer is doing besides writing a new message. */
sealed interface ComposeMode {
    data class Reply(val id: String, val name: String, val text: String) : ComposeMode
    data class Edit(val id: String, val original: String) : ComposeMode

    companion object {
        /** Through a dark-mode switch, or Android ending the app while the person is in the photo picker. */
        val Saver = androidx.compose.runtime.saveable.Saver<ComposeMode?, Any>(
            save = { m ->
                when (m) {
                    null -> arrayListOf<String>()
                    is Reply -> arrayListOf("reply", m.id, m.name, m.text)
                    is Edit -> arrayListOf("edit", m.id, m.original)
                }
            },
            restore = { kept ->
                val l = (kept as List<*>).map { it.toString() }
                when (l.firstOrNull()) {
                    "reply" -> Reply(l[1], l[2], l[3])
                    "edit" -> Edit(l[1], l[2])
                    else -> null
                }
            },
        )
    }
}

/** The text left in a chat for next time: an edit that wasn't saved is not a new message. */
internal fun draftOf(text: String, mode: ComposeMode?): String = if (mode is ComposeMode.Edit) "" else text

/**
 * The composer: attach (photo picker or files), the text, the disappearing toggle (persist:false: not saved anywhere,
 * no files) and send. A reply or an edit shows above it with a way to cancel.
 */
data class ComposerState(
    val conv: String,
    val text: String,
    val onText: (String) -> Unit,
    val mode: ComposeMode?,
    val onCancelMode: () -> Unit,
    val attachment: Attachment? = null,
    val onAttach: (Attachment?) -> Unit = {},
    val attachments: List<Attachment> = emptyList(),
    val onAddAttachments: (List<Attachment>) -> Unit = { list -> list.firstOrNull()?.let(onAttach) },
    val onRemoveAttachment: (Int) -> Unit = { onAttach(null) },
    val ephemeral: Boolean,
    val onEphemeral: (Boolean) -> Unit,
    val onSend: () -> Unit,
    /** The up arrow in an empty field, on a computer: edit my last message. */
    val onEditLast: () -> Unit = {},
    /** What this chat supports (`features`): without files or ephemeral, their buttons aren't shown. */
    val canFiles: Boolean = true,
    val canEphemeral: Boolean = true,
    /** The screen's bottom (navigation bar, keyboard): padded inside the composer's surface, which runs under it. */
    val insets: WindowInsets = WindowInsets(0),
    /**
     * In an external chat, its network (`xmpp`; [networkLabel] "XMPP"): the send button wears the network badge and is
     * read out as "Send over XMPP" (chat marks).
     */
    val network: String? = null,
    val networkLabel: String? = null,
    /** What else the attach button offers: a list, a poll, sending later. */
    val adds: List<ComposerAdd> = emptyList(),
    /** Over the field, for what is being typed at the cursor: a bot's commands, people to mention. [set] replaces the text and puts the cursor. */
    val suggestions: @Composable (text: String, cursor: Int, set: (String, Int) -> Unit) -> Unit = { _, _, _ -> },
)

/** One of the things to add that aren't files. */
data class ComposerAdd(val icon: NIcons, val title: String, val meta: String, val onClick: () -> Unit)

/**
 * The composer itself. [onPick] opens the device's file pickers; [field] is added to the text field (the desktop's
 * keys and focus); [tools] are small buttons inside the field, before the timer. Both get a way to insert text.
 */
@Composable
fun Composer(state: ComposerState, onPick: () -> Unit, field: (insert: (String) -> Unit) -> Modifier = { Modifier }, tools: @Composable (insert: (String) -> Unit) -> Unit = {}) = with(state) {
    val c = Nilaya.colors
    val editing = mode is ComposeMode.Edit
    // The text with its cursor. A text that comes from outside (an edit begun, a draft, a message sent) gets it at the end.
    var edited by remember { mutableStateOf(TextFieldValue(text, TextRange(text.length))) }
    val value = if (edited.text == text) edited else TextFieldValue(text, TextRange(text.length)).also { edited = it }
    val insert = { piece: String ->
        val at = value.selection
        val next = text.replaceRange(at.min, at.max, piece)
        edited = TextFieldValue(next, TextRange(at.min + piece.length))
        onText(next)
    }
    val allAttachments = attachments.ifEmpty { listOfNotNull(attachment) }
    val canSend = text.isNotBlank() || (allAttachments.isNotEmpty() && !editing)

    // §3 Composer: on the screen's background, padding 8 8 8 4; attach · the sf2 pill field (timer inside) · send.
    Column(modifier = Modifier.fillMaxWidth().background(c.bg).windowInsetsPadding(insets).padding(start = 4.dp, end = 8.dp, top = 8.dp, bottom = 8.dp)) {
        suggestions(value.text, value.selection.end) { next, cursor ->
            edited = TextFieldValue(next, TextRange(cursor))
            onText(next)
        }
        when (mode) {
            is ComposeMode.Reply -> ModeBar(NIcons.Reply, "Replying to ${mode.name}", mode.text, onCancelMode)
            is ComposeMode.Edit -> ModeBar(NIcons.Edit, "Editing message", mode.original, onCancelMode)
            null -> {}
        }
        if (allAttachments.isNotEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth().padding(start = 48.dp, end = 52.dp, bottom = 6.dp)
                    .horizontalScroll(rememberScrollState()),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                allAttachments.forEachIndexed { idx, att ->
                    Box(modifier = Modifier.size(68.dp)) {
                        if (att.isImage || att.mime.startsWith("video/")) {
                            AsyncImage(
                                model = att.preview,
                                contentDescription = att.name ?: if (att.isImage) "Photo" else "Video",
                                contentScale = ContentScale.Crop,
                                modifier = Modifier.size(64.dp).align(Alignment.BottomStart).clip(RoundedCornerShape(12.dp)).background(c.surface3),
                            )
                            if (att.mime.startsWith("video/")) {
                                Box(
                                    modifier = Modifier.size(24.dp).align(Alignment.Center).clip(CircleShape).background(androidx.compose.ui.graphics.Color(0x99000000)),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    NIcon(NIcons.Video, tint = androidx.compose.ui.graphics.Color.White, size = 14.dp)
                                }
                            }
                        } else {
                            Column(
                                modifier = Modifier.size(64.dp).align(Alignment.BottomStart).clip(RoundedCornerShape(12.dp)).background(c.surface2)
                                    .border(1.dp, c.border, RoundedCornerShape(12.dp)).padding(6.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.Center,
                            ) {
                                NIcon(NIcons.File, tint = c.muted, size = 20.dp)
                                NText(att.name ?: "File", style = Nilaya.type.meta, color = c.fg, maxLines = 1)
                            }
                        }
                        Box(
                            modifier = Modifier.size(22.dp).align(Alignment.TopEnd).clip(CircleShape)
                                .background(c.fg.copy(alpha = 0.82f))
                                .clickable(role = Role.Button, onClickLabel = "Remove attachment") { onRemoveAttachment(idx) },
                            contentAlignment = Alignment.Center,
                        ) {
                            NIcon(NIcons.Close, tint = c.bg, size = 13.dp)
                        }
                    }
                }
                if (canFiles && allAttachments.size < 20) {
                    Box(
                        modifier = Modifier.size(64.dp).clip(RoundedCornerShape(12.dp)).background(c.surface2)
                            .border(1.dp, c.border, RoundedCornerShape(12.dp))
                            .clickable(role = Role.Button, onClickLabel = "Add more files", onClick = onPick),
                        contentAlignment = Alignment.Center,
                    ) {
                        NIcon(NIcons.Plus, tint = c.muted, size = 22.dp)
                    }
                }
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), verticalAlignment = Alignment.Bottom, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            if (canFiles || adds.isNotEmpty()) {
                NIconButton(
                    if (canFiles) NIcons.Attach else NIcons.Plus,
                    if (ephemeral) "Disappearing messages can't carry files" else if (adds.isEmpty()) "Attach a photo or file" else "Add a file and more",
                    onClick = onPick, enabled = !ephemeral && !editing, tint = c.muted,
                )
            } else {
                androidx.compose.foundation.layout.Spacer(Modifier.size(4.dp))
            }
            val joined = mode != null || allAttachments.isNotEmpty()
            val shape = if (joined && mode != null) RoundedCornerShape(0.dp, 0.dp, 24.dp, 24.dp) else RoundedCornerShape(24.dp)
            Row(
                modifier = Modifier.weight(1f).defaultMinSize(minHeight = 48.dp).clip(shape).background(c.surface2)
                    .then(if (ephemeral) Modifier.border(2.dp, c.accent, shape) else Modifier)
                    .padding(start = 16.dp, end = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(modifier = Modifier.weight(1f).padding(vertical = 13.dp), contentAlignment = Alignment.CenterStart) {
                    if (text.isEmpty()) {
                        NText(
                            when {
                                editing -> "Edit message"
                                ephemeral -> "Disappearing message (not saved)"
                                attachment != null -> "Add a caption"
                                else -> "Message"
                            },
                            color = c.muted, maxLines = 1, style = Nilaya.type.bodyLarge,
                        )
                    }
                    BasicTextField(
                        value = value,
                        onValueChange = { edited = it; if (it.text != text) onText(it.text) },
                        textStyle = Nilaya.type.bodyLarge.copy(color = c.fg),
                        cursorBrush = SolidColor(c.accent),
                        maxLines = 6,
                        keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                        modifier = field(insert).fillMaxWidth().semantics { contentDescription = "Message" },
                    )
                }
                tools(insert)
                if (canEphemeral) NIconButton(
                    NIcons.Timer,
                    if (ephemeral) "Disappearing: on (not saved anywhere). Turn off" else "Disappearing: off. Turn on",
                    onClick = {
                        if (!ephemeral && attachment != null) {
                            NNotices.show("Remove the attachment first: disappearing messages can't carry files.")
                        } else {
                            onEphemeral(!ephemeral)
                        }
                    },
                    enabled = !editing,
                    tint = if (ephemeral) c.accent else c.muted,
                    iconSize = 22.dp,
                ) else androidx.compose.foundation.layout.Spacer(Modifier.size(8.dp))
            }
            val sendLabel = when {
                editing -> "Save"
                network == com.amolven.homewren.core.api.Phone.TEL -> "Send as a text message"
                networkLabel != null -> "Send over $networkLabel"
                else -> "Send"
            }
            Box {
                Box(
                    modifier = Modifier.size(48.dp).clip(CircleShape)
                        .background(if (canSend) c.accent else c.surface2)
                        .clickable(enabled = canSend, role = Role.Button, onClickLabel = sendLabel, onClick = onSend),
                    contentAlignment = Alignment.Center,
                ) {
                    NIcon(
                        if (editing) NIcons.Check else NIcons.Send, tint = if (canSend) c.accentFg else c.muted, size = 22.dp, stroke = 2.2f,
                        description = sendLabel,
                    )
                }
                if (!editing && network != null) {
                    com.amolven.nilaya.ui.NNetworkBadge(
                        // 18 dp, centred on the circle's edge at 45° (x 41, y 7 in the 48 dp button), so it overlaps the
                        // button by about a third, as the avatar badge sits on an avatar.
                        com.amolven.homewren.ui.networkIcon(network) ?: NIcons.NetOther, size = 18.dp, ring = c.bg,
                        modifier = Modifier.align(Alignment.TopStart).offset(x = 32.dp, y = (-2).dp),
                    )
                }
            }
        }
    }
}

/** The replying or editing strip (§3 Composer): joined to the top of the field. */
@Composable
private fun ModeBar(icon: NIcons, title: String, text: String, onCancel: () -> Unit) {
    val c = Nilaya.colors
    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 52.dp, end = 52.dp).clip(RoundedCornerShape(16.dp, 16.dp, 0.dp, 0.dp))
            .background(c.surface2).padding(start = 16.dp, end = 4.dp, top = 8.dp, bottom = 0.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        NIcon(icon, tint = c.accent, size = 18.dp)
        Column(modifier = Modifier.weight(1f)) {
            NText(title, style = Nilaya.type.label, color = c.accent, maxLines = 1)
            NText(text.replace('\n', ' '), style = Nilaya.type.body, color = c.muted, maxLines = 1)
        }
        NIconButton(NIcons.Close, "Cancel", onClick = onCancel, tint = c.muted)
    }
}
