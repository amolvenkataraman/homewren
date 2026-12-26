package com.amolven.homewren.ui

import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.Feature
import com.amolven.homewren.core.api.has
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.widthIn
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.keepTaps
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NOverlay
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.draw.shadow
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.Column
import androidx.compose.ui.unit.sp
import com.amolven.homewren.core.api.Message
import com.amolven.nilaya.ui.NActionRow
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya

/** The quick reactions; any other emoji comes from the phone's own emoji keyboard. */
val QuickReactions = listOf("👍", "❤️", "😂", "😮", "😢", "🙏")

/**
 * What can be done with a message (§3 Message actions): over a 72% scrim, the pressed bubble again where it was
 * ([anchor], its bounds in the window; centred when unknown), the reaction bar 8 dp above it and the 232 dp menu 8 dp
 * below (above the bar when it doesn't fit below). End-aligned for your own messages.
 */
@Composable
fun MessageActionsSheet(
    m: Message,
    mine: Boolean,
    owner: Boolean,
    myReactions: Set<String>,
    onDismiss: () -> Unit,
    onReact: (String) -> Unit,
    onMoreEmoji: () -> Unit,
    onReply: () -> Unit,
    onCopy: () -> Unit,
    onEdit: () -> Unit,
    onDelete: () -> Unit,
    /** Pins it for everyone here, or unpins it when [pinned]. */
    onPin: () -> Unit = {},
    pinned: Boolean = false,
    /** What this chat supports (`features`): actions it doesn't are left out. */
    can: MessageCan = MessageCan(),
    anchor: Rect? = null,
) {
    val stored = m.persist && !m.deleted
    val hasText = !m.body?.text.isNullOrEmpty()
    val c = Nilaya.colors
    NOverlay(onDismiss, dim = 0.72f) {
        Layout(
            modifier = Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing)
                .pointerInput(onDismiss) { detectTapGestures { onDismiss() } },
            content = {
                // The reaction bar.
                Box {
                    if (stored && can.react) {
                        Row(
                            modifier = Modifier.shadow(6.dp, RoundedCornerShape(28.dp)).clip(RoundedCornerShape(28.dp)).background(c.sheet).keepTaps()
                                .padding(horizontal = 6.dp, vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            QuickReactions.forEach { key ->
                                val on = key in myReactions
                                Box(
                                    modifier = Modifier.weight(1f, fill = false).widthIn(max = 44.dp).aspectRatio(1f).clip(CircleShape)
                                        .then(if (on) Modifier.background(c.accentSoft) else Modifier)
                                        .clickable(role = Role.Button, onClickLabel = if (on) "Remove $key" else "React $key") { onReact(key) },
                                    contentAlignment = Alignment.Center,
                                ) { BasicText(key, style = TextStyle(fontFamily = com.amolven.nilaya.ui.NilayaFont, fontSize = 26.sp), maxLines = 1) }
                            }
                            Box(
                                modifier = Modifier.weight(1f, fill = false).widthIn(max = 44.dp).aspectRatio(1f).clip(CircleShape).background(c.surface2)
                                    .clickable(role = Role.Button, onClickLabel = "Another emoji", onClick = onMoreEmoji),
                                contentAlignment = Alignment.Center,
                            ) { NIcon(NIcons.Plus, tint = c.muted, description = "Another emoji") }
                        }
                    }
                }
                // The bubble again, over the scrim.
                Box(modifier = Modifier.keepTaps()) { PressedBubble(m, mine, anchor) }
                // The menu.
                Column(
                    modifier = Modifier.width(232.dp).shadow(6.dp, RoundedCornerShape(16.dp)).clip(RoundedCornerShape(16.dp)).background(c.sheet)
                        .keepTaps().padding(vertical = 8.dp),
                ) {
                    if (stored && can.reply) MenuItem(NIcons.Reply, "Reply", onClick = onReply)
                    if (stored && mine && hasText && can.edit) MenuItem(NIcons.Edit, "Edit", onClick = onEdit)
                    if (hasText) MenuItem(NIcons.Copy, "Copy text", onClick = onCopy)
                    if (stored && can.pin) MenuItem(NIcons.Pushpin, if (pinned) "Unpin" else "Pin", onClick = onPin)
                    if (stored && (mine || owner) && can.delete) {
                        NDivider(Modifier.padding(vertical = 4.dp))
                        MenuItem(NIcons.Trash, "Delete", danger = true, onClick = onDelete)
                    }
                }
            },
        ) { measurables, constraints ->
            val loose = constraints.copy(minWidth = 0, minHeight = 0)
            val margin = 12.dp.roundToPx()
            val gap = 8.dp.roundToPx()
            val w = constraints.maxWidth
            val h = constraints.maxHeight
            val bar = measurables[0].measure(loose.copy(maxWidth = w - 2 * margin))
            val bubble = measurables[1].measure(loose)
            val menu = measurables[2].measure(loose)
            layout(w, h) {
                // The overlay's own origin, against the window the anchor was measured in.
                val origin = coordinates?.positionInWindow() ?: androidx.compose.ui.geometry.Offset.Zero
                val bx = anchor?.let { (it.left - origin.x).toInt() } ?: ((w - bubble.width) / 2)
                var by = anchor?.let { (it.top - origin.y).toInt() } ?: ((h - bubble.height) / 2)
                val above = bar.height + gap
                val below = gap + menu.height
                val fitsBelow = by + bubble.height + below <= h
                if (!fitsBelow && by - above - below < 0) {
                    // Neither fits: move the bubble so the bar and menu fit below and above it.
                    by = (h - bubble.height - below).coerceAtLeast(above)
                }
                by = by.coerceAtLeast(if (fitsBelow || by - above - below >= 0) above else 0)
                fun x(width: Int) = (if (mine) bx + bubble.width - width else bx).coerceIn(margin, (w - width - margin).coerceAtLeast(margin))
                bubble.place(bx, by)
                val barY = by - above
                bar.place(x(bar.width), barY)
                if (by + bubble.height + below <= h) menu.place(x(menu.width), by + bubble.height + gap)
                else menu.place(x(menu.width), (barY - gap - menu.height).coerceAtLeast(0))
            }
        }
    }
}

/** The pressed bubble, drawn over the scrim: its text (or what it holds) in its own colours. */
@Composable
private fun PressedBubble(m: Message, mine: Boolean, anchor: Rect?) {
    val c = Nilaya.colors
    val density = LocalDensity.current
    val width = anchor?.let { with(density) { it.width.toDp() } }
    val shape = RoundedCornerShape(20.dp)
    val text = m.body?.text?.takeIf { it.isNotEmpty() } ?: m.files.firstOrNull()?.let { it.name ?: "Photo" } ?: m.fallback.orEmpty()
    Box(
        modifier = Modifier.then(if (width != null) Modifier.width(width) else Modifier.widthIn(max = 296.dp)).clip(shape)
            .background(if (m.isCard) c.surface else if (mine) c.bubbleOut else c.bubbleIn).padding(horizontal = 12.dp, vertical = 8.dp),
    ) {
        BasicText(
            text, style = TextStyle(fontFamily = com.amolven.nilaya.ui.NilayaFont, fontSize = 16.sp, lineHeight = 22.sp, color = if (mine && !m.isCard) c.onBubbleOut else c.fg),
            maxLines = 12,
        )
    }
}

@Composable
private fun MenuItem(icon: NIcons, title: String, danger: Boolean = false, onClick: () -> Unit) {
    val c = Nilaya.colors
    Row(
        modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 48.dp).clickable(role = Role.Button, onClick = onClick).padding(horizontal = 16.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        NIcon(icon, tint = if (danger) c.danger else c.muted, size = 22.dp)
        NText(title, style = Nilaya.type.bodyLarge, color = if (danger) c.danger else c.fg, maxLines = 1)
    }
}

/** Which message actions a chat supports (its `features`); all by default. */
data class MessageCan(val react: Boolean = true, val reply: Boolean = true, val edit: Boolean = true, val delete: Boolean = true, val pin: Boolean = true) {
    companion object {
        /** [write]: I can write here now (a child in quiet hours can only delete, §6.13). */
        fun of(c: Conversation, write: Boolean = true) = MessageCan(
            react = write && c.has(Feature.Reactions), reply = write && c.has(Feature.Replies), edit = write && c.has(Feature.Edit),
            delete = c.has(Feature.Delete), pin = write && c.has(Feature.Pins),
        )
    }
}

/** Any emoji, from the phone's emoji keyboard: the first character typed is the reaction (§7: one grapheme). */
@Composable
fun EmojiDialog(onDismiss: () -> Unit, onPick: (String) -> Unit) {
    if (LocalDesktop.current) return EmojiGridDialog("React", onDismiss, onPick)
    var value by remember { mutableStateOf("") }
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }
    val first = firstGrapheme(value)
    val ok = first != null && first.toByteArray().size <= 64
    NDialog(onDismiss = onDismiss, title = "React with any emoji") {
        NTextField(
            value, { value = it }, label = "Emoji", modifier = Modifier.focusRequester(focus),
            imeAction = ImeAction.Done, onSubmit = { if (ok) onPick(first!!) },
        )
        NMeta("Use your keyboard's emoji key; the first one counts.", modifier = Modifier.padding(top = 6.dp))
        NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
            NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
            NButton(if (ok) "React $first" else "React", onClick = { if (ok) onPick(first!!) }, enabled = ok)
        }
    }
}

/** A computer's keyboard has no emoji key: the common ones to click, by what they show. */
val CommonEmoji: List<String> = (
    "😀 😃 😄 😁 😆 😅 😂 🤣 🙂 🙃 😉 😊 😇 🥰 😍 😘 😋 😛 😜 🤪 🤗 🤭 🤫 🤔 😐 😏 🙄 😬 😌 😔 😴 🤒 🤧 🥳 😎 🤓 😕 😟 😮 😲 😳 🥺 😢 😭 😱 😤 😡 🤯 " +
        "👍 👎 👌 ✌️ 🤞 🤙 👋 🙏 👏 🙌 💪 🤝 👀 ❤️ 🧡 💛 💚 💙 💜 🖤 💔 💯 ✅ ❌ ❓ ❗ ⭐ 🔥 🎉 🎂 🎁 🎈 " +
        "🐶 🐱 🐰 🦊 🐻 🐼 🐸 🐵 🐔 🦋 🌸 🌹 🌻 🌳 🌧️ ☀️ 🌙 🌈 ❄️ " +
        "🍎 🍌 🍓 🥑 🍞 🧀 🍳 🍕 🍔 🍟 🌮 🍛 🍜 🍣 🍦 🍪 🍫 ☕ 🍵 🍺 🍷 " +
        "🏠 🚗 🚲 🚌 ✈️ 🛒 📷 📚 💡 🔑 ⏰ 📅 🧹 🛏️ ⚽ 🎵 🎮 💊 💤"
    ).split(' ')

/** The emoji to choose from, on a computer; one click picks. */
@OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
fun EmojiGridDialog(title: String, onDismiss: () -> Unit, onPick: (String) -> Unit) {
    NDialog(onDismiss = onDismiss, title = title) {
        androidx.compose.foundation.layout.FlowRow {
            CommonEmoji.forEach { e ->
                Box(
                    modifier = Modifier.size(42.dp).clip(RoundedCornerShape(10.dp)).clickable(role = Role.Button, onClickLabel = e) { onPick(e) },
                    contentAlignment = Alignment.Center,
                ) { BasicText(e, style = TextStyle(fontFamily = com.amolven.nilaya.ui.NilayaFont, fontSize = 24.sp), maxLines = 1) }
            }
        }
    }
}

/**
 * The first user-perceived character (a whole ZWJ family or flag counts as one). Platform code: java.text.BreakIterator
 * on Android; an iOS port uses NSString's rangeOfComposedCharacterSequence.
 */
expect fun firstGrapheme(s: String): String?

/** Deleting is for everyone and can't be undone (§6.5: deleted means gone), so it asks first, in the app. */
@Composable
fun DeleteDialog(onDismiss: () -> Unit, onConfirm: () -> Unit) {
    NDialog(onDismiss = onDismiss, title = "Delete this message?") {
        NText("It's removed for everyone in the conversation, with its reactions and earlier versions. This can't be undone.", style = Nilaya.type.body, color = Nilaya.colors.muted)
        NButtonRow(modifier = Modifier.padding(top = 8.dp)) {
            NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
            NButton("Delete for everyone", onClick = onConfirm, style = NButtonStyle.Danger)
        }
    }
}
