package com.amolven.homewren.ui

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.spring
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.hoverable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.isSecondaryPressed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.unit.IntOffset
import kotlinx.coroutines.launch
import kotlin.math.roundToInt
import androidx.compose.ui.semantics.clearAndSetSemantics
import com.amolven.nilaya.ui.NIconButton
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.heading
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import coil3.compose.LocalPlatformContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import coil3.compose.AsyncImage
import coil3.compose.AsyncImagePainter
import com.amolven.homewren.core.api.Body
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.state.Pending
import com.amolven.homewren.core.state.Timeline
import com.amolven.homewren.core.text.Texts
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NPill
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

/** True when the user chose the Discord-style left-aligned message layout instead of bubbles. */
val LocalDiscordLayout = compositionLocalOf { false }

/** A reply's quoted message as shown in the bubble. */
data class QuoteView(val name: String?, val text: String, val available: Boolean)

/** Everything a message row shows, as plain values. */
data class MessageItem(
    val row: Timeline.MessageRow,
    val senderName: String,
    val avatarUrl: String?,
    val avatarId: String?,
    val quote: QuoteView?,
    val myReactions: Set<String>,
    val time: String,
    val group: Boolean,
    /** For call log rows: the viewer's wording. */
    val callLine: Calls.Line? = null,
    /** Whether a call row offers Call back (the server has calls, and we're not in one). */
    val canCallBack: Boolean = false,
    /** Whether a call row offers to leave a message (my unanswered call, §6.9). */
    val canLeaveMessage: Boolean = false,
    /** Whether this chat takes reactions (`features`): without, existing ones show but can't be tapped. */
    val canReact: Boolean = true,
    /** The sender's network beside their name in an external group ("XMPP"), or null. */
    val nameTag: String? = null,
    /** The sender's network for the badge on their avatar (chat marks), or null on HFCP. */
    val network: String? = null,
    /** On a poll or a shared list (§6.5): what its card needs; null shows its words. */
    val card: CardView? = null,
    /** "Alice used /weather", over a bot's answer. */
    val used: String? = null,
    /** The button of this message that was pressed and isn't answered yet. */
    val pressed: String? = null,
    /** Whether I can press a bot's buttons here (a member, and not in a child's quiet hours). */
    val canPress: Boolean = true,
)

/** Called by a message row. */
interface MessageHandler {
    fun menu(m: Message)
    fun reply(m: Message) {}
    fun react(m: Message, key: String)
    fun jump(id: String)
    fun openImage(m: Message, file: FileRef)
    fun openVideo(m: Message, file: FileRef) { openFile(file) }
    fun openFile(file: FileRef)
    fun refresh(m: Message)
    fun callBack(m: Message)
    fun leaveMessage(m: Message) {}
    fun press(m: Message, action: String) {}
    /** Where a bubble is on screen, so the actions overlay can draw it again in place. */
    fun placed(id: String, bounds: androidx.compose.ui.geometry.Rect) {}
}

private val bubbleText = androidx.compose.ui.text.TextStyle(fontFamily = com.amolven.nilaya.ui.NilayaFont, fontSize = 16.sp, lineHeight = 22.sp)

/** The widest a bubble gets (§3 Bubble): 72% of the chat's width, up to 296 dp; 480 dp in a computer's window. */
fun bubbleMax(width: Dp, desktop: Boolean = false): Dp = (width * 0.72f).coerceAtMost(if (desktop) 480.dp else 296.dp)

/** A bubble's shape from its place in a run (§3 Bubble): 20, with 6 on the joined corners. */
fun bubbleShape(mine: Boolean, first: Boolean, last: Boolean): RoundedCornerShape {
    val r = 20.dp
    val j = 6.dp
    return when {
        first && last -> RoundedCornerShape(r)
        mine && first -> RoundedCornerShape(r, r, j, r)
        mine && last -> RoundedCornerShape(r, j, r, r)
        mine -> RoundedCornerShape(r, j, j, r)
        first -> RoundedCornerShape(r, r, r, j)
        last -> RoundedCornerShape(j, r, r, r)
        else -> RoundedCornerShape(j, r, r, j)
    }
}

/** The day divider (§3): a centred pill, "Today", "Yesterday", a weekday, or a date. */
@Composable
fun SeparatorView(label: String) {
    Box(modifier = Modifier.fillMaxWidth().padding(vertical = 10.dp), contentAlignment = Alignment.Center) {
        NText(
            label, style = Nilaya.type.label, color = Nilaya.colors.muted, maxLines = 1,
            modifier = Modifier.clip(RoundedCornerShape(12.dp)).background(Nilaya.colors.surface2).padding(horizontal = 12.dp, vertical = 4.dp)
                .semantics { heading() },
        )
    }
}

/** Accent horizontal divider marking where new / unread messages begin. */
@Composable
fun UnreadDivider(count: Int) {
    val c = Nilaya.colors
    val label = if (count == 1) "New message" else "$count new messages"
    Row(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp)
            .semantics(mergeDescendants = true) { heading(); contentDescription = label },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(modifier = Modifier.weight(1f).height(1.dp).background(c.accent.copy(alpha = 0.45f)))
        NText(
            label, style = Nilaya.type.label, color = c.onAccentSoft, maxLines = 1,
            modifier = Modifier.clip(RoundedCornerShape(50)).background(c.accentSoft).padding(horizontal = 12.dp, vertical = 4.dp),
        )
        Box(modifier = Modifier.weight(1f).height(1.dp).background(c.accent.copy(alpha = 0.45f)))
    }
}

/** A message's text with its spans (§6.5): bold, italic, underline, strike, spoiler, code, codeblock, safe links and mentions. Never HTML. */
fun annotated(
    body: Body,
    linkColor: Color,
    codeBg: Color = Color.Black.copy(alpha = 0.14f),
    spoilerBg: Color = Color.Black.copy(alpha = 0.35f),
    revealSpoilers: Boolean = false,
): AnnotatedString = buildAnnotatedString {
    val text = body.text
    for (seg in Texts.segments(body)) {
        val piece = text.substring(seg.start, seg.end)
        val hasUnder = Texts.Style.Underline in seg.styles
        val hasStrike = Texts.Style.Strike in seg.styles
        val deco = when {
            hasUnder && hasStrike -> TextDecoration.combine(listOf(TextDecoration.Underline, TextDecoration.LineThrough))
            hasUnder -> TextDecoration.Underline
            hasStrike -> TextDecoration.LineThrough
            else -> null
        }
        val isSpoilerHidden = Texts.Style.Spoiler in seg.styles && !revealSpoilers
        val isCode = Texts.Style.Code in seg.styles || Texts.Style.CodeBlock in seg.styles
        val style = SpanStyle(
            fontWeight = if (Texts.Style.Bold in seg.styles || Texts.Style.Mention in seg.styles) FontWeight.SemiBold else null,
            fontStyle = if (Texts.Style.Italic in seg.styles) FontStyle.Italic else null,
            fontFamily = if (isCode) FontFamily.Monospace else null,
            textDecoration = deco,
            background = when {
                isSpoilerHidden -> spoilerBg
                Texts.Style.Spoiler in seg.styles -> codeBg
                isCode -> codeBg
                else -> Color.Unspecified
            },
            color = if (isSpoilerHidden) Color.Transparent else Color.Unspecified,
        )
        val href = seg.href
        if (href != null && !isSpoilerHidden) {
            withLink(LinkAnnotation.Url(href, TextLinkStyles(SpanStyle(color = linkColor, textDecoration = TextDecoration.Underline)))) {
                withStyle(style) { append(piece) }
            }
        } else {
            withStyle(style) { append(piece) }
        }
    }
}

/** Renders a message body with fenced code blocks in scrollable boxes and tap-to-reveal spoilers. */
@Composable
private fun MessageBodyText(body: Body, fg: Color, linkColor: Color, onOut: Boolean, desktop: Boolean, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    val hasSpoiler = remember(body) { body.spans.any { it.t == "spoiler" } }
    var revealSpoilers by remember(body) { mutableStateOf(false) }
    val codeBlocks = remember(body) { body.spans.filter { it.t == "codeblock" }.sortedBy { it.s } }
    val codeBg = if (onOut) Color.Black.copy(alpha = 0.18f) else c.surface3
    val spoilerBg = if (onOut) Color.Black.copy(alpha = 0.35f) else c.fg.copy(alpha = 0.75f)
    val tapSpoiler = if (hasSpoiler && !revealSpoilers) Modifier.clickable(role = Role.Button, onClickLabel = "Reveal spoiler") { revealSpoilers = true } else Modifier

    if (codeBlocks.isEmpty()) {
        Selectable(desktop) {
            BasicText(
                annotated(body, linkColor, codeBg = codeBg, spoilerBg = spoilerBg, revealSpoilers = revealSpoilers),
                style = bubbleText.copy(color = fg),
                modifier = modifier.then(tapSpoiler),
            )
        }
        return
    }

    val text = body.text
    val points = Texts.codePoints(text, 0, text.length)
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
        var pos = 0
        for (blk in codeBlocks) {
            val s = blk.s.coerceIn(0, points)
            val e = blk.e.coerceIn(s, points)
            if (s < pos) continue
            if (s > pos) {
                val startIdx = Texts.offsetByCodePoints(text, pos)
                val endIdx = Texts.offsetByCodePoints(text, s)
                val subText = text.substring(startIdx, endIdx).trimEnd('\n')
                if (subText.isNotEmpty()) {
                    val subSpans = body.spans.mapNotNull { sp ->
                        if (sp.t == "codeblock" || sp.e <= pos || sp.s >= s) null
                        else sp.copy(s = (sp.s - pos).coerceAtLeast(0), e = (sp.e - pos).coerceAtMost(s - pos))
                    }
                    Selectable(desktop) {
                        BasicText(
                            annotated(Body(subText, subSpans), linkColor, codeBg = codeBg, spoilerBg = spoilerBg, revealSpoilers = revealSpoilers),
                            style = bubbleText.copy(color = fg),
                            modifier = tapSpoiler,
                        )
                    }
                }
            }
            val codeText = text.substring(Texts.offsetByCodePoints(text, s), Texts.offsetByCodePoints(text, e))
            Column(
                modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp))
                    .background(if (onOut) Color.Black.copy(alpha = 0.25f) else c.surface2)
                    .border(1.dp, if (onOut) Color.White.copy(alpha = 0.14f) else c.border, RoundedCornerShape(10.dp))
                    .padding(horizontal = 10.dp, vertical = 8.dp),
            ) {
                blk.lang?.takeIf { it.isNotBlank() }?.let { lang ->
                    NText(lang.uppercase(), style = Nilaya.type.meta, color = if (onOut) fg.copy(alpha = 0.7f) else c.muted, maxLines = 1, modifier = Modifier.padding(bottom = 4.dp))
                }
                Selectable(desktop) {
                    BasicText(
                        codeText,
                        style = bubbleText.copy(color = fg, fontFamily = FontFamily.Monospace, fontSize = 13.sp, lineHeight = 18.sp),
                        modifier = Modifier.horizontalScroll(rememberScrollState()),
                    )
                }
            }
            pos = e
        }
        if (pos < points) {
            val startIdx = Texts.offsetByCodePoints(text, pos)
            val subText = text.substring(startIdx).trimStart('\n')
            if (subText.isNotEmpty()) {
                val leadTrim = Texts.codePoints(text.substring(startIdx), 0, text.substring(startIdx).length - subText.length)
                val base = pos + leadTrim
                val subSpans = body.spans.mapNotNull { sp ->
                    if (sp.t == "codeblock" || sp.e <= base) null
                    else sp.copy(s = (sp.s - base).coerceAtLeast(0), e = (sp.e - base).coerceAtMost(points - base))
                }
                Selectable(desktop) {
                    BasicText(
                        annotated(Body(subText, subSpans), linkColor, codeBg = codeBg, spoilerBg = spoilerBg, revealSpoilers = revealSpoilers),
                        style = bubbleText.copy(color = fg),
                        modifier = tapSpoiler,
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun MessageView(item: MessageItem, highlighted: Boolean, maxWidth: Dp, handler: MessageHandler) {
    val row = item.row
    val m = row.message
    if (m.isCall) {
        CallLogView(m, item.time, item.callLine ?: Calls.Line(m.fallback ?: "Call", false), if (item.canCallBack) { { handler.callBack(m) } } else null, if (item.canLeaveMessage) { { handler.leaveMessage(m) } } else null)
        return
    }
    val c = Nilaya.colors
    val mine = row.mine
    val eph = !m.persist
    val shape = bubbleShape(mine, row.first, row.last)
    val (fill, fg) = when {
        m.deleted -> Color.Transparent to c.muted
        eph && mine -> c.accentSoft to c.onAccentSoft
        eph -> Color.Transparent to c.fg
        mine -> c.bubbleOut to c.onBubbleOut
        else -> c.bubbleIn to c.fg
    }
    val files = if (m.deleted) emptyList() else m.files
    val images = files.filter { it.isImage && (it.thumb ?: it.url) != null }
    val videos = files.filter { it.isVideo && !it.blocked && it.url != null }
    val others = files.filter { it !in images && it !in videos }
    val hasVisualMedia = images.isNotEmpty() || videos.isNotEmpty()
    val text = when {
        m.deleted -> null
        m.body?.text?.isNotEmpty() == true -> m.body
        m.isRecording -> null
        m.type != Message.TYPE_TEXT && m.type != Message.TYPE_FILE -> m.fallback?.let { Body(it) }
        else -> null
    }
    val showAvatarSlot = item.group && !mine
    val reactions = if (m.deleted) emptyMap() else m.reactions.filterValues { it.isNotEmpty() }
    val onOut = mine && !eph && !m.deleted
    // A computer has a pointer: the text can be selected, the right button opens the actions, and two of them show
    // beside the message under the pointer. A phone: tap or hold.
    val desktop = LocalDesktop.current
    val discord = LocalDiscordLayout.current
    val pointer = remember { MutableInteractionSource() }
    val hovered by pointer.collectIsHoveredAsState()
    val haptic = LocalHapticFeedback.current
    val density = LocalDensity.current
    val swipeScope = rememberCoroutineScope()
    val canSwipeReply = !desktop && !m.deleted && m.persist
    val swipeThresholdPx = with(density) { 56.dp.toPx() }
    val swipeMaxPx = with(density) { 78.dp.toPx() }
    val swipeOffset = remember(m.id) { Animatable(0f) }
    var swipeTriggered by remember(m.id) { mutableStateOf(false) }

    val swipeModifier = if (!canSwipeReply) Modifier else Modifier.pointerInput(m.id) {
        detectHorizontalDragGestures(
            onDragEnd = {
                val fire = swipeOffset.value >= swipeThresholdPx
                swipeTriggered = false
                swipeScope.launch { swipeOffset.animateTo(0f, spring(dampingRatio = Spring.DampingRatioMediumBouncy, stiffness = Spring.StiffnessMediumLow)) }
                if (fire) handler.reply(m)
            },
            onDragCancel = {
                swipeTriggered = false
                swipeScope.launch { swipeOffset.animateTo(0f, spring(stiffness = Spring.StiffnessMedium)) }
            },
            onHorizontalDrag = { _, dragAmount ->
                val next = (swipeOffset.value + dragAmount).coerceIn(0f, swipeMaxPx)
                if (next >= swipeThresholdPx && !swipeTriggered) {
                    swipeTriggered = true
                    haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                } else if (next < swipeThresholdPx * 0.85f && swipeTriggered) {
                    swipeTriggered = false
                }
                swipeScope.launch { swipeOffset.snapTo(next) }
            },
        )
    }

    Box(modifier = Modifier.fillMaxWidth().then(swipeModifier)) {
        if (canSwipeReply && swipeOffset.value > 2f) {
            val progress = (swipeOffset.value / swipeThresholdPx).coerceIn(0f, 1f)
            Box(
                modifier = Modifier.align(Alignment.CenterStart).padding(start = 14.dp)
                    .size(32.dp).alpha(progress).clip(CircleShape)
                    .background(if (progress >= 1f) c.accent else c.surface2),
                contentAlignment = Alignment.Center,
            ) {
                NIcon(NIcons.Reply, tint = if (progress >= 1f) c.accentFg else c.muted, size = 18.dp)
            }
        }
        if (discord) {
            val click = if (desktop) Modifier.onRightClick(!m.deleted) { handler.menu(m) } else Modifier.combinedClickable(
                enabled = !m.deleted,
                role = Role.Button,
                onClickLabel = "Message actions",
                onClick = { handler.menu(m) },
                onLongClick = {
                    haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                    handler.menu(m)
                },
            )
            Column(
                modifier = Modifier.fillMaxWidth()
                    .offset { IntOffset(swipeOffset.value.roundToInt(), 0) }
                    .then(if (highlighted) Modifier.background(c.accentSoft) else Modifier)
                    .then(if (desktop) Modifier.hoverable(pointer) else Modifier)
                    .then(click)
                    .padding(horizontal = 14.dp, vertical = if (row.first) 6.dp else 2.dp),
            ) {
                item.quote?.let { q ->
                    Row(
                        modifier = Modifier.padding(start = 48.dp, bottom = 3.dp).clickable(role = Role.Button, onClickLabel = "Show the quoted message") { m.replyTo?.let(handler::jump) },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        NIcon(NIcons.Reply, tint = c.muted, size = 14.dp)
                        NText(q.name ?: "Reply", style = Nilaya.type.label, color = c.muted, maxLines = 1)
                        NText(q.text, style = Nilaya.type.meta, color = c.muted, maxLines = 1)
                    }
                }
                Row(verticalAlignment = Alignment.Top, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Box(modifier = Modifier.width(36.dp), contentAlignment = Alignment.TopCenter) {
                        if (row.first) PersonAvatar(item.senderName, item.avatarUrl, item.avatarId, size = 36.dp, key = m.from.addr, network = item.network)
                    }
                    Column(
                        modifier = Modifier.weight(1f).onGloballyPositioned { handler.placed(m.id, it.boundsInWindow()) },
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        if (row.first) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                NText(
                                    if (mine) "You" else item.senderName,
                                    style = Nilaya.type.bodyLargeStrong,
                                    color = if (mine) c.accent else c.fg,
                                    maxLines = 1,
                                )
                                item.nameTag?.let { NText(it, style = Nilaya.type.meta, color = c.muted, maxLines = 1) }
                                NText(item.time, style = Nilaya.type.meta, color = c.muted, maxLines = 1)
                            }
                        }
                        item.used?.let { NMeta(it, maxLines = 1) }
                        val card = item.card.takeIf { m.isCard }
                        if (m.deleted) {
                            NText("Message deleted", style = bubbleText.copy(fontStyle = FontStyle.Italic), color = c.muted)
                        } else if (card != null) {
                            Column(modifier = Modifier.widthIn(max = 336.dp).cardPanel()) { CardContent(m, card) }
                        } else {
                            if (text != null) {
                                MessageBodyText(text, fg = c.fg, linkColor = c.accent, onOut = false, desktop = desktop)
                            }
                            if (images.size == 1) InlineImage(m, images[0], RoundedCornerShape(12.dp), handler)
                            else if (images.size > 1) ImageGrid(m, images, handler)
                            videos.forEach { f -> InlineVideo(m, f, RoundedCornerShape(12.dp), handler) }
                            others.forEach { f ->
                                if (f.isAudio && f.url != null) {
                                    Box(modifier = Modifier.clip(RoundedCornerShape(12.dp)).background(c.surface2)) {
                                        VoiceMessageRow(f, m.voicemail?.seconds, voicemail = m.voicemail != null, fg = c.fg, onOut = false, recording = m.isRecording, onFailed = { handler.refresh(m) })
                                    }
                                    if (f === others.first { it.isAudio }) m.transcript?.let { TranscriptText(it, c.fg, false) }
                                } else {
                                    Box(modifier = Modifier.clip(RoundedCornerShape(12.dp)).background(c.surface2)) {
                                        FileRow(f, c.fg, false, onClick = { handler.openFile(f) })
                                    }
                                }
                            }
                        }
                        if (!m.deleted) m.actions?.takeIf { it.isNotEmpty() }?.let { MessageButtons(it, item.pressed, item.canPress) { a -> handler.press(m, a) } }
                        if (reactions.isNotEmpty()) Reactions(m, reactions, item, false, handler)
                        m.undelivered?.takeIf { mine && !m.deleted }?.let { why ->
                            Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                NIcon(NIcons.Alert, tint = c.danger, size = 16.dp)
                                NText("Not delivered" + if (why.isBlank()) "" else ": $why", style = Nilaya.type.meta, color = c.danger)
                            }
                        }
                        if (m.edited && !m.deleted || row.seen.isNotEmpty() || (eph && !m.deleted)) {
                            MetaLine(item, eph, Modifier)
                        }
                    }
                }
            }
        } else Column(
            modifier = Modifier.fillMaxWidth()
                .offset { IntOffset(swipeOffset.value.roundToInt(), 0) }
                .then(if (highlighted) Modifier.background(c.accentSoft) else Modifier)
                .then(if (desktop) Modifier.hoverable(pointer) else Modifier)
                .padding(horizontal = 12.dp)
                .padding(top = if (row.first) 8.dp else 2.dp),
            horizontalAlignment = if (mine) Alignment.End else Alignment.Start,
        ) {
        if (row.showName) {
            NText(
                listOfNotNull(item.senderName, item.nameTag).joinToString(" · "), style = Nilaya.type.label, color = c.muted, maxLines = 1,
                modifier = Modifier.padding(start = if (showAvatarSlot) 52.dp else 12.dp, top = 0.dp, bottom = 4.dp),
            )
        }
        item.used?.let { NMeta(it, modifier = Modifier.padding(start = if (showAvatarSlot) 52.dp else 12.dp, bottom = 4.dp), maxLines = 1) }
        Row(verticalAlignment = Alignment.Bottom, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (showAvatarSlot) {
                Box(modifier = Modifier.width(32.dp)) {
                    if (row.last) PersonAvatar(item.senderName, item.avatarUrl, item.avatarId, size = 32.dp, key = m.from.addr, network = item.network)
                }
            }
            val beside: @Composable () -> Unit = {
                if (desktop && m.persist && !m.deleted) PointerActions(hovered, item.canReact, mine, onReact = { handler.menu(m) }, onReply = { handler.reply(m) })
            }
            if (mine) beside()
            // A card is a little wider than a bubble, and always as wide as it may be.
            val card = item.card.takeIf { m.isCard }
            val cardWidth = (maxWidth * 1.12f).coerceAtMost(336.dp)
            Column(horizontalAlignment = if (mine) Alignment.End else Alignment.Start, modifier = Modifier.widthIn(max = if (card != null) cardWidth else maxWidth).weight(1f, fill = false)) {
                val click = if (desktop) Modifier.onRightClick(!m.deleted) { handler.menu(m) } else Modifier.combinedClickable(
                    enabled = !m.deleted,
                    role = Role.Button,
                    onClickLabel = "Message actions",
                    onClick = { handler.menu(m) },
                    onLongClick = {
                        haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                        handler.menu(m)
                    },
                )
                if (card != null) Column(
                    // Its rows and buttons take their own taps; anywhere else opens the message's actions.
                    modifier = Modifier.width(cardWidth).onGloballyPositioned { handler.placed(m.id, it.boundsInWindow()) }.cardPanel().then(click),
                ) { CardContent(m, card) }
                else Column(
                    modifier = Modifier
                        .onGloballyPositioned { handler.placed(m.id, it.boundsInWindow()) }
                        .clip(shape)
                        .background(fill)
                        .then(
                            when {
                                m.deleted -> Modifier.border(1.dp, c.border, shape)
                                eph -> Modifier.drawBehind {
                                    drawRoundRect(
                                        color = if (mine) c.accent else c.borderStrong,
                                        cornerRadius = CornerRadius(20.dp.toPx()),
                                        style = Stroke(width = 2.dp.toPx(), pathEffect = PathEffect.dashPathEffect(floatArrayOf(10f, 8f))),
                                    )
                                }
                                !mine && c.bubbleInBorder != Color.Transparent -> Modifier.border(1.dp, c.bubbleInBorder, shape)
                                else -> Modifier
                            },
                        )
                        .then(click)
                        .padding(if (hasVisualMedia) 4.dp else 0.dp),
                ) {
                    if (m.deleted) {
                        NText("Message deleted", style = bubbleText.copy(fontStyle = FontStyle.Italic), color = c.muted,
                            modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp))
                    } else {
                        item.quote?.let { q -> QuoteBlock(q, onOut, onClick = { m.replyTo?.let(handler::jump) }) }
                        if (images.size == 1) {
                            InlineImage(m, images[0], RoundedCornerShape(16.dp), handler)
                        } else if (images.size > 1) {
                            ImageGrid(m, images, handler)
                        }
                        videos.forEach { f ->
                            InlineVideo(m, f, RoundedCornerShape(16.dp), handler)
                        }
                        others.forEach { f ->
                            if (f.isAudio && f.url != null) {
                                VoiceMessageRow(f, m.voicemail?.seconds, voicemail = m.voicemail != null, fg = fg, onOut = onOut, recording = m.isRecording, onFailed = { handler.refresh(m) })
                                if (f === others.first { it.isAudio }) m.transcript?.let { TranscriptText(it, fg, onOut) }
                            } else FileRow(f, fg, onOut, onClick = { handler.openFile(f) })
                        }
                        if (m.isRecording && others.isEmpty()) Row(
                            modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp), horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            Box(Modifier.padding(top = 3.dp)) { RecordGlyph(fg) }
                            Column {
                                NText(m.fallback ?: "Call recording", style = Nilaya.type.bodyStrong, color = fg)
                                NText("Only people who were in the call can play it.", style = Nilaya.type.meta, color = fg.copy(alpha = 0.85f))
                            }
                        }
                        if (text != null) {
                            MessageBodyText(
                                text, fg = fg, linkColor = if (onOut) c.onBubbleOut else c.accent, onOut = onOut, desktop = desktop,
                                modifier = Modifier.padding(
                                    start = if (hasVisualMedia) 8.dp else 12.dp, end = if (hasVisualMedia) 8.dp else 12.dp,
                                    top = if (hasVisualMedia) 8.dp else if (item.quote != null) 0.dp else 8.dp,
                                    bottom = if (hasVisualMedia) 4.dp else 8.dp,
                                ),
                            )
                        }
                    }
                }
                if (!m.deleted) m.actions?.takeIf { it.isNotEmpty() }?.let { MessageButtons(it, item.pressed, item.canPress) { a -> handler.press(m, a) } }
                if (reactions.isNotEmpty()) Reactions(m, reactions, item, mine, handler)
            }
            if (!mine) beside()
        }
        // A bridge couldn't deliver it (§10.4): said on every such message, not only the last of a run.
        m.undelivered?.takeIf { mine && !m.deleted }?.let { why ->
            Row(modifier = Modifier.padding(top = 4.dp, start = 4.dp, end = 4.dp).widthIn(max = maxWidth), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                NIcon(NIcons.Alert, tint = c.danger, size = 16.dp)
                NText("Not delivered" + if (why.isBlank()) "" else ": $why", style = Nilaya.type.meta, color = c.danger)
            }
        }
        MetaLine(item, eph, Modifier.padding(start = if (showAvatarSlot) 44.dp else 4.dp, end = 4.dp))
        }
    }
}

/** The message under the pointer (a computer): React (with everything else that can be done) and Reply, in its row's free space. */
@Composable
private fun PointerActions(shown: Boolean, canReact: Boolean, mine: Boolean, onReact: () -> Unit, onReply: () -> Unit) {
    val c = Nilaya.colors
    // Always laid out, so nothing moves when the pointer passes.
    Row(modifier = Modifier.alpha(if (shown) 1f else 0f).clearAndSetSemantics { }) {
        val reply = @Composable { NIconButton(NIcons.Reply, "Reply", onClick = onReply, tint = c.muted, iconSize = 18.dp, modifier = Modifier.size(32.dp)) }
        if (mine) reply()
        NIconButton(if (canReact) NIcons.Smile else NIcons.More, "React and more", onClick = onReact, tint = c.muted, iconSize = 18.dp, modifier = Modifier.size(32.dp))
        if (!mine) reply()
    }
}

/** Text that can be selected with the mouse, on a computer. */
@Composable
private fun Selectable(on: Boolean, content: @Composable () -> Unit) {
    if (on) SelectionContainer(content = content) else content()
}

/** The mouse's right button; nothing inside sees it (a text's own Copy menu would come up too). */
private fun Modifier.onRightClick(enabled: Boolean, onClick: () -> Unit): Modifier = if (!enabled) this else pointerInput(onClick) {
    awaitPointerEventScope {
        while (true) {
            val e = awaitPointerEvent(PointerEventPass.Initial)
            if (e.type != PointerEventType.Press || !e.buttons.isSecondaryPressed) continue
            e.changes.forEach { it.consume() }
            onClick()
        }
    }
}

/** Reaction chips (§3 Bubble): overlapping the bubble's bottom by 6 dp, 8 dp in from its start or end, a 2 dp ring. */
@Composable
private fun Reactions(m: Message, reactions: Map<String, List<String>>, item: MessageItem, mine: Boolean, handler: MessageHandler) {
    val c = Nilaya.colors
    Row(
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        modifier = Modifier.offset(y = (-6).dp).padding(horizontal = 8.dp),
    ) {
        reactions.forEach { (key, who) ->
            val me = key in item.myReactions
            val shape = RoundedCornerShape(13.dp)
            val label = "$key, ${who.size} ${if (who.size == 1) "person" else "people"}${if (me) " including you" else ""}"
            Row(
                modifier = Modifier.height(26.dp).clip(shape).background(c.bg).padding(2.dp).clip(shape)
                    .background(if (me) c.accentSoft else c.surface2)
                    .then(
                        if (item.canReact) Modifier.clickable(role = Role.Button, onClickLabel = if (me) "Remove yours" else "React") { handler.react(m, key) }
                        else Modifier,
                    )
                    .semantics(mergeDescendants = true) { contentDescription = label }
                    .padding(horizontal = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                NText("$key ${who.size}", style = Nilaya.type.meta.copy(fontSize = 13.sp), color = if (me) c.onAccentSoft else c.fg, maxLines = 1)
            }
        }
    }
}

/**
 * The meta line (§3 Bubble), under the last bubble of a run only: a timer if it disappears, the time, "Edited",
 * "Seen" or "Seen by …" with the double tick in the accent.
 */
@Composable
private fun MetaLine(item: MessageItem, eph: Boolean, modifier: Modifier) {
    val row = item.row
    val m = row.message
    val c = Nilaya.colors
    val parts = listOfNotNull(
        if (eph && !m.deleted) "Not saved" else null,
        if (row.last) item.time else null,
        if (m.edited && !m.deleted) "Edited" else null,
        row.seen.ifEmpty { null },
    )
    if (parts.isEmpty() || (!row.last && !m.edited)) return
    Row(
        modifier = modifier.padding(top = 4.dp, bottom = if (row.last) 4.dp else 0.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (eph && !m.deleted) NIcon(NIcons.Timer, tint = c.muted, size = 14.dp)
        NText(parts.joinToString(" · "), style = Nilaya.type.meta, color = c.muted, maxLines = 2)
        if (row.seen.isNotEmpty()) NIcon(NIcons.Checks, tint = c.accent, size = 16.dp)
    }
}

@Composable
private fun QuoteBlock(q: QuoteView, onOut: Boolean, onClick: () -> Unit) {
    val c = Nilaya.colors
    val fill = when {
        !onOut -> c.surface3
        c.dark -> Color.Black.copy(alpha = 0.14f)
        else -> Color.White.copy(alpha = 0.16f)
    }
    val fg = if (onOut) c.onBubbleOut else c.fg
    Column(
        modifier = Modifier.padding(start = 8.dp, end = 8.dp, top = 8.dp, bottom = 6.dp).clip(RoundedCornerShape(12.dp)).background(fill)
            .clickable(role = Role.Button, onClickLabel = "Show the quoted message", onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 6.dp),
    ) {
        NText(q.name ?: "Reply", style = Nilaya.type.label, color = if (onOut) c.onBubbleOut else c.accent, maxLines = 1)
        NText(q.text, style = Nilaya.type.body.copy(fontStyle = if (q.available) FontStyle.Normal else FontStyle.Italic), color = fg, maxLines = 2)
    }
}

/** A photo in a message: the server's thumbnail, sized from the file's dimensions; tap for the zoomable viewer. */
@Composable
private fun InlineImage(m: Message, f: FileRef, shape: RoundedCornerShape, handler: MessageHandler) {
    val context = LocalPlatformContext.current
    val url = f.thumb ?: f.url ?: return
    val w = f.w ?: 4
    val h = f.h ?: 3
    // The bubble's width (264 dp) at the photo's ratio, between 4:3 landscape and 264×330 portrait (§3 Photo).
    var retried by remember(m.id) { mutableStateOf(false) }
    val request = remember(url) { imageRequest(context, url, "${f.id}:${if (f.thumb != null) "thumb" else "full"}") }
    AsyncImage(
        model = request,
        contentDescription = f.name ?: "Photo",
        contentScale = ContentScale.Crop,
        onState = { state ->
            // Signed URLs expire after some hours: fetch the message again once for fresh ones (§6.6).
            if (state is AsyncImagePainter.State.Error && !retried) {
                retried = true
                handler.refresh(m)
            }
        },
        modifier = Modifier.size(264.dp, (264f * h / w).coerceIn(198f, 330f).dp)
            .clip(shape).background(Nilaya.colors.surface3)
            .clickable(role = Role.Image, onClickLabel = "Open photo") { handler.openImage(m, f) },
    )
}

/** Multiple photos in a message: a compact 2-column grid matching the web app. */
@Composable
private fun ImageGrid(m: Message, files: List<FileRef>, handler: MessageHandler) {
    val context = LocalPlatformContext.current
    val tileShape = RoundedCornerShape(12.dp)
    Column(
        modifier = Modifier.width(264.dp).clip(RoundedCornerShape(16.dp)),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        var idx = 0
        if (files.size % 2 == 1) {
            val f = files[0]
            val url = f.thumb ?: f.url
            if (url != null) {
                AsyncImage(
                    model = remember(url) { imageRequest(context, url, "${f.id}:${if (f.thumb != null) "thumb" else "full"}") },
                    contentDescription = f.name ?: "Photo",
                    contentScale = ContentScale.Crop,
                    modifier = Modifier.fillMaxWidth().height(160.dp).clip(tileShape).background(Nilaya.colors.surface3)
                        .clickable(role = Role.Image, onClickLabel = "Open photo") { handler.openImage(m, f) },
                )
            }
            idx = 1
        }
        while (idx < files.size) {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                for (j in idx until (idx + 2).coerceAtMost(files.size)) {
                    val f = files[j]
                    val url = f.thumb ?: f.url
                    if (url != null) {
                        AsyncImage(
                            model = remember(url) { imageRequest(context, url, "${f.id}:${if (f.thumb != null) "thumb" else "full"}") },
                            contentDescription = f.name ?: "Photo",
                            contentScale = ContentScale.Crop,
                            modifier = Modifier.weight(1f).height(130.dp).clip(tileShape).background(Nilaya.colors.surface3)
                                .clickable(role = Role.Image, onClickLabel = "Open photo") { handler.openImage(m, f) },
                        )
                    }
                }
            }
            idx += 2
        }
    }
}

/** A video in a message: an inline preview card with a play badge; tap opens the in-app video viewer. */
@Composable
private fun InlineVideo(m: Message, f: FileRef, shape: RoundedCornerShape, handler: MessageHandler) {
    val label = listOfNotNull(f.name?.takeIf { it.isNotBlank() } ?: "Video", Texts.bytes(f.size).ifEmpty { null }).joinToString(" · ")
    Box(
        modifier = Modifier.size(256.dp, 152.dp).clip(shape).background(Color(0xFF12151C))
            .clickable(role = Role.Button, onClickLabel = "Play video") { handler.openVideo(m, f) },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier.size(52.dp).clip(CircleShape).background(Color(0xB3000000)),
            contentAlignment = Alignment.Center,
        ) {
            NIcon(NIcons.Video, tint = Color.White, size = 26.dp)
        }
        Box(
            modifier = Modifier.align(Alignment.BottomStart).fillMaxWidth().background(Color(0x99000000))
                .padding(horizontal = 10.dp, vertical = 6.dp),
        ) {
            NText(label, style = Nilaya.type.meta, color = Color.White, maxLines = 1)
        }
    }
}

/** A file in a message (§3 File): a 44 dp tile with the file icon, the name, then size and type. */
@Composable
private fun FileRow(f: FileRef, fg: Color, onOut: Boolean, onClick: () -> Unit) {
    val c = Nilaya.colors
    val kind = f.name?.substringAfterLast('.', "")?.uppercase()?.takeIf { it.isNotEmpty() && it.length <= 5 } ?: f.mime?.substringAfter('/')?.uppercase()
    Row(
        modifier = Modifier.widthIn(min = 220.dp).clickable(enabled = !f.blocked, role = Role.Button, onClickLabel = "Open file", onClick = onClick).padding(10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(
            modifier = Modifier.size(44.dp).clip(RoundedCornerShape(12.dp)).background(if (onOut) Color.Black.copy(alpha = 0.14f) else c.surface3),
            contentAlignment = Alignment.Center,
        ) { NIcon(NIcons.File, tint = fg) }
        Column(modifier = Modifier.weight(1f, fill = false)) {
            NText(f.name ?: "File", style = Nilaya.type.bodyLargeStrong, color = fg, maxLines = 1)
            if (f.blocked) NText("Your account can't open this attachment", style = Nilaya.type.meta, color = fg.copy(alpha = 0.85f))
            else NText(listOfNotNull(Texts.bytes(f.size).ifEmpty { null }, kind).joinToString(" · "), style = Nilaya.type.meta, color = fg.copy(alpha = 0.85f), maxLines = 1)
        }
        if (!onOut && !f.blocked) NIcon(NIcons.Download, tint = fg)
    }
}

/**
 * A call log row (`hfcp.call`, §6.9): centred, worded for the viewer ("Voice call · No answer" for the caller,
 * "Missed voice call" in red for those who missed it), with Call back or, for my own unanswered call,
 * Leave a message.
 */
@OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
fun CallLogView(m: Message, time: String, line: Calls.Line, onCallBack: (() -> Unit)?, onLeaveMessage: (() -> Unit)? = null) {
    val c = Nilaya.colors
    val tint = if (line.missed) c.danger else c.muted
    androidx.compose.foundation.layout.FlowRow(
        modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp, horizontal = 12.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.clip(RoundedCornerShape(50)).background(c.surface2).padding(horizontal = 12.dp, vertical = 6.dp)
                .semantics(mergeDescendants = true) { contentDescription = "${line.text}, $time" },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            NIcon(if (line.missed) NIcons.PhoneMissed else if (m.call?.video == true) NIcons.Video else NIcons.Phone, tint = tint, size = 16.dp)
            NText(line.text, style = Nilaya.type.meta, color = if (line.missed) c.danger else c.fg, maxLines = 1)
            NMeta(time, maxLines = 1)
        }
        if (onLeaveMessage != null) RowAction("Leave a message", onLeaveMessage)
        else if (onCallBack != null) RowAction("Call back", onCallBack)
    }
}

/** A small outlined button beside a call log row. */
@Composable
private fun RowAction(text: String, onClick: () -> Unit) {
    val c = Nilaya.colors
    Box(
        modifier = Modifier.clip(RoundedCornerShape(50)).border(1.dp, c.border, RoundedCornerShape(50))
            .clickable(role = Role.Button, onClick = onClick).padding(horizontal = 12.dp, vertical = 6.dp),
    ) { NText(text, style = Nilaya.type.meta, color = c.accent, maxLines = 1) }
}

/** Our message on its way: shown at once, retried with the same txn. The meta line says Sending, or Not sent. */
@Composable
fun PendingView(row: Timeline.PendingRow, maxWidth: Dp, onRetry: () -> Unit, onDiscard: () -> Unit) {
    val c = Nilaya.colors
    val p = row.pending
    val shape = bubbleShape(true, row.first, row.last)
    val context = LocalPlatformContext.current
    val fg = if (p.persist) c.onBubbleOut else c.onAccentSoft
    Column(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp).padding(top = if (row.first) 8.dp else 2.dp),
        horizontalAlignment = Alignment.End,
    ) {
        Column(
            modifier = Modifier.widthIn(max = maxWidth).alpha(if (p.status == Pending.Status.Failed) 0.6f else 1f).clip(shape)
                .background(if (p.persist) c.bubbleOut else c.accentSoft).padding(if (p.previewIsImage) 4.dp else 0.dp),
        ) {
            val preview = p.previewUri
            if (p.previewUris.size > 1) {
                Row(modifier = Modifier.padding(4.dp), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    p.previewUris.take(3).forEach { (uri, isImg) ->
                        if (isImg) {
                            AsyncImage(
                                model = remember(uri) { coil3.request.ImageRequest.Builder(context).data(uri).build() },
                                contentDescription = "Photo",
                                contentScale = ContentScale.Crop,
                                modifier = Modifier.size(76.dp).clip(RoundedCornerShape(12.dp)),
                            )
                        } else {
                            Box(
                                modifier = Modifier.size(76.dp).clip(RoundedCornerShape(12.dp)).background(Color.Black.copy(alpha = 0.14f)),
                                contentAlignment = Alignment.Center,
                            ) { NIcon(NIcons.File, tint = fg) }
                        }
                    }
                }
                if (p.previewUris.size > 3) {
                    NText("+${p.previewUris.size - 3} more", style = Nilaya.type.meta, color = fg.copy(alpha = 0.9f), modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp))
                }
            } else if (preview != null && p.previewIsImage) {
                AsyncImage(
                    model = remember(preview) { coil3.request.ImageRequest.Builder(context).data(preview).build() },
                    contentDescription = p.fileName ?: "Photo",
                    contentScale = ContentScale.Crop,
                    modifier = Modifier.size(264.dp, 198.dp).clip(RoundedCornerShape(16.dp)),
                )
            } else if (p.fileName != null) {
                Row(modifier = Modifier.padding(10.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Box(
                        modifier = Modifier.size(44.dp).clip(RoundedCornerShape(12.dp)).background(Color.Black.copy(alpha = 0.14f)),
                        contentAlignment = Alignment.Center,
                    ) { NIcon(if (p.voicemail != null) NIcons.Voicemail else NIcons.File, tint = fg) }
                    NText(p.voicemail?.let { "Voicemail · ${com.amolven.homewren.core.api.Phone.length(it.seconds)}" } ?: p.fileName.orEmpty(), style = Nilaya.type.bodyLargeStrong, color = fg, maxLines = 1)
                }
            }
            p.text?.let {
                NText(it, style = bubbleText, color = fg, modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp))
            }
        }
        if (row.last || p.status != Pending.Status.Sending) {
            Row(
                modifier = Modifier.padding(horizontal = 4.dp, vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                when (p.status) {
                    Pending.Status.Sending -> {
                        val total = p.allUploads.size
                        val done = p.allFileRefs.size
                        val label = when {
                            total > 1 && done < total -> "Uploading ${done + 1}/$total"
                            total == 1 && done == 0 -> "Uploading"
                            else -> "Sending"
                        }
                        NText(label, style = Nilaya.type.meta, color = c.muted)
                        NIcon(NIcons.History, tint = c.muted, size = 16.dp)
                    }
                    Pending.Status.Retrying -> {
                        NText("Not delivered yet, retrying", style = Nilaya.type.meta, color = c.muted)
                        NButton("Retry now", onClick = onRetry, style = NButtonStyle.Text, compact = true)
                    }
                    Pending.Status.Failed -> {
                        Row(
                            modifier = Modifier.clip(RoundedCornerShape(8.dp)).clickable(role = Role.Button, onClickLabel = "Retry", onClick = onRetry)
                                .padding(vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            NIcon(NIcons.Info, tint = c.danger, size = 16.dp)
                            NText(Texts.notSent(p.error), style = Nilaya.type.meta, color = c.danger, maxLines = 2)
                        }
                        NButton("Discard", onClick = onDiscard, style = NButtonStyle.Text, compact = true)
                    }
                }
            }
        }
    }
}

/** "Erin is typing" (§3 Typing indicator): a bubble with three dots, then the words. */
@Composable
fun TypingView(names: List<String>, group: Boolean, avatar: (@Composable () -> Unit)? = null) {
    val label = when (names.size) {
        1 -> "${names[0]} is typing"
        2 -> "${names[0]} and ${names[1]} are typing"
        else -> "${names.size} people are typing"
    }
    val c = Nilaya.colors
    val shape = RoundedCornerShape(20.dp)
    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, top = 8.dp, bottom = 4.dp)
            .semantics { contentDescription = label; liveRegion = LiveRegionMode.Polite },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (group && avatar != null) avatar()
        Row(
            modifier = Modifier.clip(shape).background(c.bubbleIn)
                .then(if (c.bubbleInBorder != Color.Transparent) Modifier.border(1.dp, c.bubbleInBorder, shape) else Modifier)
                .padding(horizontal = 14.dp, vertical = 15.dp),
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            listOf(1f, 0.7f, 0.45f).forEach { a -> Box(modifier = Modifier.size(7.dp).alpha(a).clip(CircleShape).background(c.muted)) }
        }
        NText(label, style = Nilaya.type.meta, color = c.muted, maxLines = 1)
    }
}
