package com.amolven.hcp.ui

import android.annotation.SuppressLint
import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import com.amolven.nilaya.ui.NNotices
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.offset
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.unit.dp
import coil3.compose.AsyncImage
import com.amolven.hcp.core.api.Upload
import com.amolven.nilaya.ui.NActionRow
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya
import kotlinx.io.RawSource
import kotlinx.io.asSource

/** A file the person picked (photo picker or document picker), read through Android's content resolver. */
@SuppressLint("Recycle") // the cursor is closed by use {}
class UriUpload(private val context: Context, val uri: Uri) : Upload {
    override val name: String?
    override val size: Long
    override val mime: String = context.contentResolver.getType(uri) ?: "application/octet-stream"

    init {
        var n: String? = null
        var s = -1L
        runCatching {
            context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { c ->
                if (c.moveToFirst()) {
                    n = c.getString(0)
                    if (!c.isNull(1)) s = c.getLong(1)
                }
            }
        }
        name = n
        size = s
    }

    val isImage: Boolean get() = mime.startsWith("image/")

    override fun open(): RawSource = (context.contentResolver.openInputStream(uri) ?: error("Can't read the file")).asSource()
}

/** What the composer is doing besides writing a new message. */
sealed interface ComposeMode {
    data class Reply(val id: String, val name: String, val text: String) : ComposeMode
    data class Edit(val id: String, val original: String) : ComposeMode
}

/**
 * The composer: attach (photo picker or files), the text, the disappearing toggle (persist:false: not saved anywhere,
 * no files) and send. A reply or an edit shows above it with a way to cancel.
 */
@Composable
fun Composer(
    text: String,
    onText: (String) -> Unit,
    mode: ComposeMode?,
    onCancelMode: () -> Unit,
    attachment: UriUpload?,
    onAttach: (UriUpload?) -> Unit,
    ephemeral: Boolean,
    onEphemeral: (Boolean) -> Unit,
    onSend: () -> Unit,
    /** What this chat supports (`features`): without files or ephemeral, their buttons aren't shown. */
    canFiles: Boolean = true,
    canEphemeral: Boolean = true,
    /** The screen's bottom (navigation bar, keyboard): padded inside the composer's surface, which runs under it. */
    insets: WindowInsets = WindowInsets(0),
    /**
     * In an external chat, its network (`xmpp`; [networkLabel] "XMPP"): the send button wears the network badge and is
     * read out as "Send over XMPP" (chat marks).
     */
    network: String? = null,
    networkLabel: String? = null,
) {
    val c = Nilaya.colors
    val context = LocalContext.current
    var attachMenu by remember { mutableStateOf(false) }
    val photo = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri -> uri?.let { onAttach(UriUpload(context, it)) } }
    val document = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri -> uri?.let { onAttach(UriUpload(context, it)) } }
    val editing = mode is ComposeMode.Edit
    val canSend = text.isNotBlank() || (attachment != null && !editing)

    // §3 Composer: on the screen's background, padding 8 8 8 4; attach · the sf2 pill field (timer inside) · send.
    Column(modifier = Modifier.fillMaxWidth().background(c.bg).windowInsetsPadding(insets).padding(start = 4.dp, end = 8.dp, top = 8.dp, bottom = 8.dp)) {
        when (mode) {
            is ComposeMode.Reply -> ModeBar(NIcons.Reply, "Replying to ${mode.name}", mode.text, onCancelMode)
            is ComposeMode.Edit -> ModeBar(NIcons.Edit, "Editing message", mode.original, onCancelMode)
            null -> {}
        }
        if (attachment != null) {
            Row(
                modifier = Modifier.fillMaxWidth().padding(start = 52.dp, end = 56.dp).clip(RoundedCornerShape(16.dp, 16.dp, 0.dp, 0.dp))
                    .background(c.surface2).padding(start = 8.dp, top = 8.dp, bottom = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                if (attachment.isImage) {
                    AsyncImage(
                        model = attachment.uri, contentDescription = attachment.name ?: "Photo", contentScale = ContentScale.Crop,
                        modifier = Modifier.size(48.dp).clip(RoundedCornerShape(Nilaya.radiusSm)),
                    )
                } else {
                    Box(modifier = Modifier.size(48.dp).clip(RoundedCornerShape(12.dp)).background(c.surface3), contentAlignment = Alignment.Center) {
                        NIcon(NIcons.File, tint = c.muted)
                    }
                }
                Column(modifier = Modifier.weight(1f)) {
                    NText(attachment.name ?: if (attachment.isImage) "Photo" else "File", maxLines = 1)
                    NMeta(com.amolven.hcp.core.text.Texts.bytes(attachment.size.takeIf { it >= 0 }), maxLines = 1)
                }
                NIconButton(NIcons.Close, "Remove attachment", onClick = { onAttach(null) }, tint = c.muted)
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), verticalAlignment = Alignment.Bottom, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            if (canFiles) {
                NIconButton(
                    NIcons.Attach, if (ephemeral) "Disappearing messages can't carry files" else "Attach a photo or file",
                    onClick = { attachMenu = true }, enabled = !ephemeral && !editing, tint = c.muted,
                )
            } else {
                androidx.compose.foundation.layout.Spacer(Modifier.size(4.dp))
            }
            val joined = mode != null || attachment != null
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
                        value = text,
                        onValueChange = onText,
                        textStyle = Nilaya.type.bodyLarge.copy(color = c.fg),
                        cursorBrush = SolidColor(c.accent),
                        maxLines = 6,
                        keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                        modifier = Modifier.fillMaxWidth().semantics { contentDescription = "Message" },
                    )
                }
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
                network == com.amolven.hcp.core.api.Phone.TEL -> "Send as a text message"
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
                        com.amolven.hcp.ui.networkIcon(network) ?: NIcons.NetOther, size = 18.dp, ring = c.bg,
                        modifier = Modifier.align(Alignment.TopStart).offset(x = 32.dp, y = (-2).dp),
                    )
                }
            }
        }
    }
    if (attachMenu) {
        SheetOverlay(onDismiss = { attachMenu = false }) {
            NActionRow(NIcons.Photo, "Photo or video", "From the phone's photo picker") {
                attachMenu = false
                photo.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
            }
            NActionRow(NIcons.File, "File", "Any document on the phone") {
                attachMenu = false
                document.launch(arrayOf("*/*"))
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
