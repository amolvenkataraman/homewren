package com.amolven.homewren.calls

import androidx.compose.foundation.layout.only
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.layout.width
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.offset
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.sp
import kotlin.math.roundToInt
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.ui.DialKeys
import com.amolven.homewren.ui.SecurityLockPill
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.calls.Recordings
import com.amolven.homewren.session.Chat
import com.amolven.homewren.ui.PersonAvatar
import com.amolven.homewren.ui.SheetOverlay
import com.amolven.nilaya.ui.NActionRow
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya
import org.webrtc.VideoTrack
import kotlinx.coroutines.delay

private val CallBg = Color(0xFF0B0D10)
// The call palette (mobile-design SPEC §2.4): calls are always dark.
private val TileBg = Color(0xFF25303C)
private val White = Color.White
private val On = Color(0xFFE5EAF0)
private val OnInk = Color(0xFF0F141A)
private val Dim = Color(0xFFC4CCD8)
private val Green = Color(0xFF15803D)
private val Red = Color(0xFFC62828)

/** The whole call UI: ringing, connecting, in the call, and a moment to say how it ended. */
@Composable
fun CallScreen(chat: Chat, activity: CallActivity, answer: MutableState<Boolean?>, inPip: Boolean) {
    val m = chat.callManager
    val s by m.state.collectAsState()
    val ask = rememberCallPermissions()

    // Answer tapped on the notification: ask for what the call needs, then join.
    LaunchedEffect(answer.value, s.phase) {
        val video = answer.value ?: return@LaunchedEffect
        if (s.phase != CallManager.Phase.Incoming) {
            answer.value = null
            return@LaunchedEffect
        }
        answer.value = null
        val call = s.call ?: return@LaunchedEffect
        ask(video) { g -> m.join(call, video = video && g.camera) }
    }

    Box(modifier = Modifier.fillMaxSize().background(CallBg)) {
        when (s.phase) {
            CallManager.Phase.Idle -> {
                // "Call ended" stays 4 s (§4.7 ca-ended); touching it keeps it until a button is tapped.
                var held by remember(s.outcome) { mutableStateOf(false) }
                val voicemail by chat.voicemail.state.collectAsState()
                val offered = voicemail.phase == VoicemailRecorder.Phase.Offer
                val close = {
                    m.clearOutcome()
                    if (offered) chat.voicemail.cancel()
                    activity.finish()
                }
                LaunchedEffect(s.outcome, held, offered) {
                    if (held) return@LaunchedEffect
                    if (s.outcome != null) delay(if (offered) 10_000 else 4_000)
                    close()
                }
                s.outcome?.let { words ->
                    val name = s.outcomeTitle
                    val conv = s.outcomeConv
                    if (name == null || conv == null) Centered(words)
                    else Box(Modifier.fillMaxSize().pointerInput(Unit) {
                        awaitPointerEventScope { while (true) { awaitPointerEvent(androidx.compose.ui.input.pointer.PointerEventPass.Initial); held = true } }
                    }) {
                        CallEndedLayout(
                            name, words, avatar = { PersonAvatar(name, null, null, size = 128.dp) },
                            onCallAgain = if (m.available()) { {
                                val kind = s.outcomeKind
                                ask(kind == "video") { g -> m.start(conv, if (kind == "video" && !g.camera) "audio" else kind, s.outcomeLine) }
                            } } else null,
                            onMessage = if (chat.store.entry(conv)?.info?.callsOnly == true) null else { {
                                m.clearOutcome()
                                openChat(activity, conv)
                                activity.finish()
                            } },
                            onClose = close,
                            onLeaveMessage = if (offered) { {
                                m.clearOutcome()
                                voicemail.call?.let(chat.voicemail::begin)
                                openChat(activity, conv)
                                activity.finish()
                            } } else null,
                        )
                    }
                }
            }
            CallManager.Phase.Incoming -> Incoming(chat, s, onDecline = { m.decline() }, onAnswer = { video ->
                val call = s.call ?: return@Incoming
                ask(video) { g -> m.join(call, video = video && g.camera) }
            })
            else -> if (inPip) PipView(chat) else InCall(chat, s, activity)
        }
    }
}

/** The app itself, at [conv]. */
private fun openChat(activity: CallActivity, conv: String) = activity.startActivity(
    android.content.Intent(activity, com.amolven.homewren.MainActivity::class.java)
        .putExtra(com.amolven.homewren.MainActivity.EXTRA_CONV, conv)
        .addFlags(android.content.Intent.FLAG_ACTIVITY_NEW_TASK or android.content.Intent.FLAG_ACTIVITY_CLEAR_TOP or android.content.Intent.FLAG_ACTIVITY_SINGLE_TOP),
)

@Composable
private fun Centered(text: String) {
    Box(modifier = Modifier.fillMaxSize().padding(24.dp), contentAlignment = Alignment.Center) {
        NText(text, style = Nilaya.type.heading, color = White)
    }
}

/** Someone is calling: who, and Decline / Answer (for video: voice only or with video). */
@Composable
private fun Incoming(chat: Chat, s: CallManager.State, onDecline: () -> Unit, onAnswer: (video: Boolean) -> Unit) {
    val call = s.call ?: return
    val caller = remember(call.id) { chat.callManager.ringer.caller(chat, call) }
    BackHandler { /* stays until answered or declined; the notification stays too */ }
    val context = androidx.compose.ui.platform.LocalContext.current
    var replying by remember(call.id) { mutableStateOf(false) }
    IncomingLayout(
        name = caller.name,
        subtitle = (if (call.video) "Video call" else if (call.bridged) "Phone call" else "Voice call") +
            ((caller.title ?: chat.callManager.ringer.via(chat, call))?.let { " · $it" } ?: ""),
        video = call.video,
        tint = com.amolven.nilaya.ui.NAvatarColors.of(caller.name),
        avatar = { PersonAvatar(caller.name, caller.avatarUrl, caller.avatarId, size = 120.dp) },
        lock = { SecurityLockPill(chat) },
        onDecline = onDecline,
        onAnswer = onAnswer,
        recorded = Recordings.before(call, chat.store::isMe, chat.store::personName),
        onReply = if (chat.session != null && chat.store.entry(call.conv)?.info?.callsOnly != true) { { replying = true } } else null,
    )
    if (replying) {
        QuickReplies(
            onDismiss = { replying = false },
            onPick = { text ->
                // Declines, then sends the text to the chat the call came from, as the composer would.
                replying = false
                onDecline()
                chat.session?.send(call.conv, text)
            },
            onWrite = {
                replying = false
                onDecline()
                context.startActivity(
                    android.content.Intent(context, com.amolven.homewren.MainActivity::class.java)
                        .putExtra(com.amolven.homewren.MainActivity.EXTRA_CONV, call.conv)
                        .addFlags(android.content.Intent.FLAG_ACTIVITY_NEW_TASK or android.content.Intent.FLAG_ACTIVITY_CLEAR_TOP or android.content.Intent.FLAG_ACTIVITY_SINGLE_TOP),
                )
            },
        )
    }
}

/** "Reply with a message": three short answers that decline and send, or write your own in the chat. */
@Composable
internal fun QuickReplies(onDismiss: () -> Unit, onPick: (String) -> Unit, onWrite: () -> Unit) {
    com.amolven.nilaya.ui.NOverlay(onDismiss, dim = 0.55f, darkStatus = true, darkNav = true) {
        Column(
            modifier = Modifier.align(Alignment.BottomCenter).fillMaxWidth()
                .clip(RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)).background(Color(0xFF1A222C))
                .clickable(interactionSource = null, indication = null, onClick = {})
                .windowInsetsPadding(WindowInsets.safeDrawing.only(androidx.compose.foundation.layout.WindowInsetsSides.Bottom))
                .padding(top = 8.dp, bottom = 8.dp),
        ) {
            Box(Modifier.align(Alignment.CenterHorizontally).padding(vertical = 8.dp).size(32.dp, 4.dp).clip(CircleShape).background(Color(0x66FFFFFF)))
            NText("Reply with a message", style = Nilaya.type.title, color = White, modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 4.dp, bottom = 8.dp))
            listOf("Can't talk now. I'll call you back.", "I'll call you later.", "On my way.").forEach { text ->
                Row(
                    modifier = Modifier.fillMaxWidth().height(56.dp).clickable(role = Role.Button) { onPick(text) }.padding(horizontal = 24.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(16.dp),
                ) {
                    NIcon(NIcons.Send, tint = Dim, size = 20.dp)
                    NText(text, style = Nilaya.type.bodyLarge, color = White, maxLines = 1)
                }
            }
            Row(
                modifier = Modifier.fillMaxWidth().height(56.dp).clickable(role = Role.Button, onClick = onWrite).padding(horizontal = 24.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                NIcon(NIcons.Edit, tint = Dim, size = 20.dp)
                NText("Write your own…", style = Nilaya.type.bodyLarge, color = White, maxLines = 1)
            }
        }
    }
}

/**
 * The incoming call as drawn (§4.7 `ca-incoming-voice`, `-video`): a soft tint of the caller's colour at the top, the
 * lock pill centred, the caller 96 dp down, then Decline at the start and Answer at the end; a video call offers
 * "Answer without video" above them. No state of its own (also rendered on the computer for review).
 */
@Composable
internal fun IncomingLayout(
    name: String,
    subtitle: String,
    video: Boolean,
    avatar: @Composable () -> Unit,
    lock: @Composable () -> Unit,
    onDecline: () -> Unit,
    onAnswer: (video: Boolean) -> Unit,
    tint: Color = Color(0xFF7B3FA0),
    onReply: (() -> Unit)? = null,
    recorded: String? = null,
) {
    Box(
        modifier = Modifier.fillMaxSize().background(CallBg)
            .background(Brush.radialGradient(listOf(tint.copy(alpha = 0.33f), Color.Transparent), center = androidx.compose.ui.geometry.Offset(Float.POSITIVE_INFINITY / 2, 0f), radius = 1400f)),
    ) {
        Column(
            modifier = Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing).padding(horizontal = 24.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Box(Modifier.padding(top = 16.dp)) { lock() }
            Spacer(Modifier.height(72.dp))
            avatar()
            NText(name, style = Nilaya.type.display.copy(textAlign = TextAlign.Center), color = White, maxLines = 2, modifier = Modifier.padding(top = 20.dp))
            NText(subtitle, style = Nilaya.type.bodyLarge.copy(textAlign = TextAlign.Center), color = Dim, modifier = Modifier.padding(top = 6.dp))
            recorded?.let {
                Row(Modifier.padding(top = 14.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    RecordDot()
                    NText(it, style = Nilaya.type.bodyStrong, color = White)
                }
            }
            Spacer(Modifier.weight(1f))
            if (video) {
                Pill(NIcons.Phone, "Answer without video", { onAnswer(false) })
                Spacer(Modifier.height(28.dp))
            } else if (onReply != null) {
                Pill(NIcons.Chat, "Reply with a message", onReply)
                Spacer(Modifier.height(28.dp))
            }
            Row(modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.Top) {
                RoundButton(Glyph.HangUp, "Decline", Red, large = true, onClick = onDecline)
                RoundButton(if (video) Glyph.Icon(NIcons.Video) else Glyph.Answer, "Answer", Green, large = true) { onAnswer(video) }
            }
            Spacer(Modifier.height(32.dp))
        }
    }
}

/** A 40 dp pill (white at 8%) above a row of call buttons. */
@Composable
private fun Pill(icon: NIcons, text: String, onClick: () -> Unit) {
    Row(
        modifier = Modifier.height(40.dp).clip(RoundedCornerShape(20.dp)).background(Color(0x14FFFFFF))
            .clickable(role = Role.Button, onClick = onClick).padding(horizontal = 16.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        NIcon(icon, tint = White, size = 18.dp)
        NText(text, style = Nilaya.type.button, color = White, maxLines = 1)
    }
}

/** What a call button shows: an outline icon, or the filled handset (answer) or the handset turned to hang up. */
private sealed interface Glyph {
    data class Icon(val icon: NIcons) : Glyph
    data object Answer : Glyph
    data object HangUp : Glyph
}

/**
 * The glyph itself. Hanging up is the phone's handset turned 135°, lying flat, filled: the red button of every phone
 * (the dialer's, WhatsApp's); never a handset with a cross through it.
 */
@Composable
private fun GlyphIcon(glyph: Glyph, tint: Color, size: Dp) {
    when (glyph) {
        is Glyph.Icon -> NIcon(glyph.icon, tint = tint, size = size)
        Glyph.Answer -> NIcon(NIcons.Phone, tint = tint, size = size, filled = true)
        // Turned, the handset is narrower than the icon's box: drawn a little larger to look the same size.
        Glyph.HangUp -> NIcon(NIcons.End, tint = tint, size = size * 1.2f, filled = true)
    }
}

/** A round call button with its label under it (the incoming call's, and a voice call's row). */
@Composable
private fun RoundButton(glyph: Glyph, label: String, fill: Color, large: Boolean = false, selected: Boolean = false, onClick: () -> Unit) {
    val size = if (large) 72.dp else 56.dp
    Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.width(if (large) 96.dp else 76.dp)) {
        Box(
            modifier = Modifier.size(size).clip(CircleShape).background(if (selected) On else fill)
                .clickable(role = Role.Button, onClickLabel = label, onClick = onClick)
                .semantics { contentDescription = label },
            contentAlignment = Alignment.Center,
        ) { GlyphIcon(glyph, tint = if (selected) OnInk else White, size = if (large) 30.dp else 24.dp) }
        NText(label, style = Nilaya.type.meta.copy(textAlign = TextAlign.Center), color = Dim, maxLines = 1, modifier = Modifier.padding(top = 8.dp))
    }
}

/**
 * The compact control bar of a video call and a group call: a dark pill of small round buttons, the red hang-up at
 * the end (WhatsApp's and the dialer's video controls). Labels are spoken, not drawn, so the picture stays big.
 */
@Composable
private fun CallBar(content: @Composable () -> Unit) {
    Row(
        modifier = Modifier.padding(horizontal = 12.dp).height(80.dp).clip(RoundedCornerShape(36.dp)).background(Color(0xDB141A21)).padding(horizontal = 14.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) { content() }
}

/** One of [CallBar]'s buttons: 52 dp round, white when [selected] (muted, camera off), red for hanging up. */
@Composable
private fun BarButton(glyph: Glyph, label: String, selected: Boolean = false, fill: Color = TileBg, onClick: () -> Unit) {
    Box(
        modifier = Modifier.size(52.dp).clip(CircleShape).background(if (selected) On else fill)
            .clickable(role = Role.Button, onClickLabel = label, onClick = onClick)
            .semantics { contentDescription = label },
        contentAlignment = Alignment.Center,
    ) { GlyphIcon(glyph, tint = if (selected) OnInk else White, size = 24.dp) }
}

/** [t]'s camera track while it is on, or null. */
private fun videoOf(t: TileInfo): VideoTrack? = t.p.video?.takeIf { t.p.cameraOn }

private val Amber = Color(0xFFFBBF24)

/** A tile's subject: one device in the call, with its label and member. */
private data class TileInfo(val p: Peer, val label: String, val addr: String?, val local: Boolean)

private fun tiles(chat: Chat, conv: String): List<TileInfo> {
    val m = chat.callManager
    val store = chat.store
    val e = store.entry(conv)
    val people = m.people()
    val labels = Calls.labels(people.map { it.second }, store::isMe) { addr -> e?.let { store.nameIn(it, addr) } ?: store.personName(addr) }
    return people.map { (p, who) -> TileInfo(p, labels[who.identity] ?: "Someone", who.addr, who.local) }
}

@Composable
private fun InCall(chat: Chat, s: CallManager.State, activity: CallActivity) {
    val m = chat.callManager
    val store = chat.store
    val rv by m.roomVersion.collectAsState()
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    var audioSheet by remember { mutableStateOf(false) }
    var endMenu by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        while (true) {
            now = System.currentTimeMillis()
            delay(1_000)
        }
    }
    val e = store.entry(s.conv)
    val title = e?.let(store::title) ?: "Call"
    val status = when (s.phase) {
        CallManager.Phase.Connecting -> "Connecting…"
        CallManager.Phase.Outgoing -> s.call?.takeIf { it.bridged }?.let(Phone::remoteText) ?: "Ringing…"
        else -> Calls.clock(now - s.since)
    }
    val list = remember(rv, s) { tiles(chat, s.conv) }
    val micOn = remember(rv) { m.micOn() }
    val camOn = remember(rv) { m.cameraOn() }
    val selected = remember(rv) { m.selectedAudio() }
    val canEnd = s.call?.let { c -> Calls.canEndForEveryone(c, store::isMe, e?.isGroup == true, e?.let(store::amOwner) == true) } == true

    BackHandler { if (!activity.enterPipIfVideo()) activity.finish() }

    val recording = RecordingControls(
        by = s.recording?.let { Recordings.startedBy(it.by, store::isMe, store::personName) }, note = s.recordingNote, busy = s.recordingBusy,
        onToggle = if (s.recording != null || m.canRecord()) { { m.toggleRecording() } } else null,
    )
    val group = e?.isGroup == true
    if (group) {
        GroupCallLayout(
            title = "$title · ${list.size}", status = status, warning = s.warning,
            lock = { SecurityLockPill(chat) },
            tiles = list, tile = { t, mod -> Tile(chat, s.conv, t, mod) },
            micOn = micOn, camOn = camOn, audio = audioRoute(selected), canEnd = canEnd,
            onMinimize = { if (!activity.enterPipIfVideo()) activity.finish() },
            onMore = { endMenu = true },
            onMic = { m.toggleMic() }, onCamera = { m.toggleCamera() }, onFlip = { m.switchCamera() },
            onAudio = { audioSheet = true }, onHangUp = { m.hangUp() }, recording = recording,
        )
    } else {
        val other = list.firstOrNull { !it.local }
        val me = list.firstOrNull { it.local }
        val otherVideo = other?.let { videoOf(it) }
        val myVideo = me?.let { videoOf(it) }
        val member = other?.addr?.let { a -> e?.let { store.memberOf(it, a) } }
        // Through a bridge the other device in the session is the bridge (or, while asking, the person who may take
        // the call): the call is with the chat's person all along.
        val bridged = s.call?.takeIf { it.bridged }
        val person = if (bridged != null) e?.let(store::avatarMember) else member
        val name = if (bridged != null) title else member?.displayName?.ifBlank { null } ?: other?.label ?: title
        var keypad by remember { mutableStateOf(false) }
        var passing by remember { mutableStateOf(false) }
        var trouble by remember { mutableStateOf<String?>(null) }
        val targets = Phone.transferTargets(bridged, store.lines)
        var controls by remember { mutableStateOf(true) }
        LaunchedEffect(controls, otherVideo != null) {
            if (controls && otherVideo != null) {
                delay(4_000)
                controls = false
            }
        }
        OneToOneLayout(
            name = name, status = status, warning = trouble ?: s.warning,
            lock = { SecurityLockPill(chat) },
            avatar = { PersonAvatar(name, person?.avatarUrl, person?.avatar, size = 128.dp, key = person?.addr ?: name) },
            phone = bridged?.let { c ->
                PhoneControls(
                    line = c.line?.label,
                    note = c.transferredFrom?.takeIf { it.state == "asking" }?.let { t -> store.personName(t.by).let { "You’re talking to $it. The caller is on hold until $it hands the call over." } }
                        ?: Phone.transferText(c, store::personName).ifEmpty { null },
                    onHandOver = if (c.transfer?.state == "talking") { { m.completeTransfer { trouble = it } } } else null,
                    onTakeBack = if (Phone.transferring(c)) { { m.cancelTransfer { trouble = it } } } else null,
                    onTransfer = if (targets.isNotEmpty() && s.phase == CallManager.Phase.Live) { { passing = true } } else null,
                    keypad = keypad, keys = s.keys, onKeypad = { keypad = !keypad }, onKey = { m.pressKey(it) },
                )
            },
            remoteVideo = if (otherVideo != null) ({ VideoView(chat, otherVideo, false, Modifier.fillMaxSize()) }) else null,
            selfVideo = if (myVideo != null) ({ VideoView(chat, myVideo, me.p.mirror, Modifier.fillMaxSize()) }) else null,
            controlsVisible = controls, onTap = { controls = !controls },
            micOn = micOn, camOn = camOn, audio = audioRoute(selected),
            onMinimize = { if (!activity.enterPipIfVideo()) activity.finish() },
            onMic = { m.toggleMic() }, onCamera = { m.toggleCamera() }, onFlip = { m.switchCamera() },
            onAudio = { audioSheet = true }, onHangUp = { m.hangUp() }, recording = recording,
            onLeaveMessage = if (s.phase == CallManager.Phase.Outgoing && s.call?.takesVoicemail == true) { {
                m.leaveMessage()
                openChat(activity, s.conv)
                activity.finish()
            } } else null,
        )
        if (passing) SheetOverlay(onDismiss = { passing = false }) {
            TransferChoices(targets, store::personName) { to, mode ->
                passing = false
                trouble = null
                m.transfer(to, mode) { trouble = it }
            }
        }
    }

    if (audioSheet) {
        SheetOverlay(onDismiss = { audioSheet = false }) {
            val devices = m.audioDevices()
            AudioRoutes(devices.map(::audioRoute), devices.indexOf(selected)) { i ->
                audioSheet = false
                m.selectAudio(devices[i])
            }
        }
    }
    if (endMenu) {
        SheetOverlay(onDismiss = { endMenu = false }) {
            NActionRow(NIcons.End, "Leave", "The call goes on for the others") {
                endMenu = false
                m.hangUp()
            }
            NActionRow(NIcons.Close, "End for everyone", "Hangs up every device in the call", danger = true) {
                endMenu = false
                m.endForEveryone()
            }
        }
    }
}

/** What a call through a bridge has besides a voice call's controls (§10.11): a keypad, and passing the call on. */
internal data class PhoneControls(
    /** The line it goes over, as its owner named it. */
    val line: String?,
    /** What a transfer is doing: "Ringing Bob. The caller is on hold." */
    val note: String? = null,
    val onHandOver: (() -> Unit)? = null,
    val onTakeBack: (() -> Unit)? = null,
    /** Null when there's nobody to pass the call to. */
    val onTransfer: (() -> Unit)? = null,
    val keypad: Boolean = false,
    val keys: String = "",
    val onKeypad: () -> Unit = {},
    val onKey: (String) -> Unit = {},
)

/** A transfer under way, with Hand over (once they agreed) and Take back. */
@Composable
private fun TransferNote(text: String, p: PhoneControls) {
    Column(
        modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 16.dp).clip(RoundedCornerShape(20.dp)).background(Color(0x1FFFFFFF)).padding(horizontal = 16.dp, vertical = 12.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        NText(text, style = Nilaya.type.body.copy(textAlign = TextAlign.Center), color = White)
        if (p.onHandOver != null || p.onTakeBack != null) Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            p.onTakeBack?.let { NotePill("Take back", TileBg, it) }
            p.onHandOver?.let { NotePill("Hand over", Green, it) }
        }
    }
}

@Composable
private fun NotePill(label: String, fill: Color, onClick: () -> Unit) {
    Box(
        modifier = Modifier.height(48.dp).clip(CircleShape).background(fill).clickable(role = Role.Button, onClick = onClick).padding(horizontal = 20.dp),
        contentAlignment = Alignment.Center,
    ) { NText(label, style = Nilaya.type.button, color = White, maxLines = 1) }
}

/** A phone call's controls in two rows: Keypad and Transfer, then route · Mute · End. */
@Composable
private fun PhoneRows(p: PhoneControls, audio: AudioRoute, micOn: Boolean, onAudio: () -> Unit, onMic: () -> Unit, onHangUp: () -> Unit) {
    Column(
        modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 12.dp).clip(RoundedCornerShape(32.dp))
            .background(Color(0x0FFFFFFF)).padding(start = 12.dp, end = 12.dp, top = 16.dp, bottom = 20.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly) {
            RoundButton(Glyph.Icon(NIcons.Keypad), "Keypad", TileBg, onClick = p.onKeypad)
            p.onTransfer?.let { RoundButton(Glyph.Icon(NIcons.Transfer), "Transfer", TileBg, onClick = it) }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly) {
            RoundButton(Glyph.Icon(audio.icon), audio.name, TileBg, selected = audio.icon == NIcons.Speaker, onClick = onAudio)
            RoundButton(Glyph.Icon(if (micOn) NIcons.Mic else NIcons.MicOff), if (micOn) "Mute" else "Unmute", TileBg, selected = !micOn, onClick = onMic)
            RoundButton(Glyph.HangUp, "End", Red, onClick = onHangUp)
        }
    }
}

/**
 * The call with its keypad open. End, Mute and Hide stay at the bottom whatever the phone's size; the rest scrolls above
 * them when it doesn't fit.
 */
@Composable
private fun androidx.compose.foundation.layout.ColumnScope.KeypadCall(
    name: String,
    status: String,
    warning: String?,
    p: PhoneControls,
    micOn: Boolean,
    onMic: () -> Unit,
    onHangUp: () -> Unit,
) {
    Column(
        modifier = Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        NText(name, style = Nilaya.type.heading.copy(textAlign = TextAlign.Center), color = White, maxLines = 2, modifier = Modifier.padding(horizontal = 24.dp))
        NText(status, style = Nilaya.type.body, color = Dim, modifier = Modifier.padding(top = 2.dp))
        warning?.let { NText(it, style = Nilaya.type.meta, color = Amber, modifier = Modifier.padding(top = 4.dp, start = 24.dp, end = 24.dp)) }
        p.note?.let { TransferNote(it, p) }
        NText(p.keys, style = Nilaya.type.heading, color = White, maxLines = 1, modifier = Modifier.padding(vertical = 8.dp).height(32.dp))
        DialKeys(p.onKey, onDark = true, modifier = Modifier.padding(bottom = 12.dp))
    }
    Row(modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 12.dp), horizontalArrangement = Arrangement.SpaceEvenly) {
        RoundButton(Glyph.Icon(NIcons.Keypad), "Hide keypad", TileBg, selected = true, onClick = p.onKeypad)
        RoundButton(Glyph.Icon(if (micOn) NIcons.Mic else NIcons.MicOff), if (micOn) "Mute" else "Unmute", TileBg, selected = !micOn, onClick = onMic)
        RoundButton(Glyph.HangUp, "End", Red, onClick = onHangUp)
    }
}

/** Who to pass the call to, and how: ask first (the caller waits on hold) or at once. */
@Composable
internal fun TransferChoices(people: List<String>, name: (String) -> String, onPick: (to: String, mode: String) -> Unit) {
    NText("Transfer the call", style = Nilaya.type.title, modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
    people.forEach { a ->
        NActionRow(NIcons.Phone, "Ask ${name(a)} first", "You talk to them while the caller is on hold") { onPick(a, "ask") }
        NActionRow(NIcons.Transfer, "Transfer to ${name(a)} now", "If they don’t take it, the call comes back to you") { onPick(a, "now") }
    }
}

/** What a call shows and offers about recording it (§6.9). */
internal data class RecordingControls(
    /** "started by Alice" while it is recorded. */
    val by: String? = null,
    /** Why the last one ended. */
    val note: String? = null,
    val busy: Boolean = false,
    /** Record or stop; null when this server doesn't let us. */
    val onToggle: (() -> Unit)? = null,
)

@Composable
private fun RecordDot(size: Dp = 10.dp) {
    Box(Modifier.size(size).clip(CircleShape).background(Color(0xFFEF4444)))
}

/** The mark: on every view of the call for as long as it is recorded; nothing hides it. */
@Composable
private fun RecordingMark(r: RecordingControls, modifier: Modifier = Modifier) {
    if (r.by == null && r.note == null) return
    Row(
        modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp).semantics { liveRegion = androidx.compose.ui.semantics.LiveRegionMode.Assertive },
        horizontalArrangement = Arrangement.Center,
    ) {
        if (r.by != null) Row(
            modifier = Modifier.clip(RoundedCornerShape(20.dp)).background(Color(0xFF450A0A)).border(1.dp, Color(0x99EF4444), RoundedCornerShape(20.dp)).padding(horizontal = 14.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            RecordDot()
            NText("Recording · ${r.by}", style = Nilaya.type.bodyStrong, color = White, maxLines = 2)
        } else NText(
            r.note!!, style = Nilaya.type.body.copy(textAlign = TextAlign.Center), color = White,
            modifier = Modifier.clip(RoundedCornerShape(20.dp)).background(Color(0xE025303C)).padding(horizontal = 14.dp, vertical = 8.dp),
        )
    }
}

/** Record, or stop: anyone in the call may stop it. */
@Composable
private fun RecordPill(r: RecordingControls, modifier: Modifier = Modifier) {
    val toggle = r.onToggle ?: return
    Row(
        modifier = modifier.height(48.dp).clip(CircleShape).background(if (r.by != null && !r.busy) On else TileBg)
            .clickable(role = Role.Button, onClick = toggle).padding(horizontal = 18.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        RecordDot(12.dp)
        NText(
            if (r.busy) "Telling everyone…" else if (r.by != null) "Stop recording" else "Record", style = Nilaya.type.button,
            color = if (r.by != null && !r.busy) OnInk else White, maxLines = 1,
        )
    }
}

/** The scrims that keep white text and controls readable over video. */
private val TopScrim = Brush.verticalGradient(listOf(Color(0x8C000000), Color.Transparent))
private val BottomScrim = Brush.verticalGradient(listOf(Color.Transparent, Color(0x66000000)))

/**
 * A call between two people, as a phone call looks (the dialer, WhatsApp); no state of its own, so it is also
 * rendered on the computer for review. With [remoteVideo] the other person's camera fills the whole screen, edge to
 * edge; [selfVideo] is a small picture in a corner (drag it; it snaps to the nearest corner); the name and time sit
 * small at the top and the compact control bar at the bottom, both over the video; [onTap] shows and hides them.
 * Without it (a voice call, or their camera is off): their picture in the middle, name and time under it, and one
 * row of controls near the bottom, hang-up in red.
 */
@Composable
internal fun OneToOneLayout(
    name: String,
    status: String,
    warning: String?,
    lock: @Composable () -> Unit,
    avatar: @Composable () -> Unit,
    remoteVideo: (@Composable BoxScope.() -> Unit)?,
    selfVideo: (@Composable BoxScope.() -> Unit)?,
    controlsVisible: Boolean,
    onTap: () -> Unit,
    micOn: Boolean,
    camOn: Boolean,
    audio: AudioRoute,
    onMinimize: () -> Unit,
    onMic: () -> Unit,
    onCamera: () -> Unit,
    onFlip: () -> Unit,
    onAudio: () -> Unit,
    onHangUp: () -> Unit,
    phone: PhoneControls? = null,
    onLeaveMessage: (() -> Unit)? = null,
    recording: RecordingControls = RecordingControls(),
) {
    if (remoteVideo == null) {
        Box(Modifier.fillMaxSize().background(CallBg)) {
            Column(
                modifier = Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MinimizeButton(onMinimize)
                    Spacer(Modifier.weight(1f))
                    lock()
                }
                RecordingMark(recording)
                if (phone?.keypad == true) {
                    KeypadCall(name, status, warning, phone, micOn, onMic, onHangUp)
                    return@Column
                }
                run {
                    Spacer(Modifier.height(if (phone != null) (if (recording.by != null) 16.dp else 40.dp) else if (recording.by != null) 34.dp else 72.dp))
                    avatar()
                }
                NText(name, style = Nilaya.type.display.copy(textAlign = TextAlign.Center), color = White, maxLines = 2, modifier = Modifier.padding(top = 20.dp, start = 24.dp, end = 24.dp))
                NText(status, style = Nilaya.type.bodyLarge, color = Dim, modifier = Modifier.padding(top = 6.dp))
                Row(modifier = Modifier.padding(top = 10.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    NIcon(audio.icon, tint = Dim, size = 14.dp)
                    NText(audio.name + (phone?.line?.let { " · from $it" } ?: ""), style = Nilaya.type.meta, color = Dim, maxLines = 1)
                }
                warning?.let { NText(it, style = Nilaya.type.meta, color = Amber, modifier = Modifier.padding(top = 8.dp, start = 24.dp, end = 24.dp)) }
                phone?.note?.let { TransferNote(it, phone) }
                Spacer(Modifier.weight(1f))
                RecordPill(recording, Modifier.padding(bottom = 16.dp))
                if (phone != null) {
                    PhoneRows(phone, audio, micOn, onAudio, onMic, onHangUp)
                    return@Column
                }
                onLeaveMessage?.let {
                    Pill(NIcons.Voicemail, "Leave a message", it)
                    Spacer(Modifier.height(28.dp))
                }
                // One row of controls in a soft container (§4.7 ca-voice): route · Video · Mute · End.
                Row(
                    modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 12.dp).clip(RoundedCornerShape(32.dp))
                        .background(Color(0x0FFFFFFF)).padding(start = 12.dp, end = 12.dp, top = 16.dp, bottom = 28.dp),
                    horizontalArrangement = Arrangement.SpaceEvenly,
                    verticalAlignment = Alignment.Top,
                ) {
                    RoundButton(Glyph.Icon(audio.icon), audio.name, TileBg, selected = audio.icon == NIcons.Speaker, onClick = onAudio)
                    RoundButton(Glyph.Icon(if (camOn) NIcons.Video else NIcons.VideoOff), "Video", TileBg, selected = camOn, onClick = onCamera)
                    RoundButton(Glyph.Icon(if (micOn) NIcons.Mic else NIcons.MicOff), if (micOn) "Mute" else "Unmute", TileBg, selected = !micOn, onClick = onMic)
                    RoundButton(Glyph.HangUp, "End", Red, onClick = onHangUp)
                }
            }
            if (selfVideo != null) SelfPip(selfVideo)
        }
        return
    }
    Box(
        Modifier.fillMaxSize().background(Color.Black)
            .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null, onClickLabel = "Show or hide the controls", onClick = onTap),
    ) {
        remoteVideo()
        if (selfVideo != null) SelfPip(selfVideo, raised = controlsVisible, marked = recording.by != null || recording.note != null)
        // Outside what fades: the mark stays when the controls go.
        RecordingMark(
            recording,
            Modifier.align(Alignment.TopCenter).windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top)).padding(top = 64.dp),
        )
        AnimatedVisibility(controlsVisible, enter = fadeIn(), exit = fadeOut(), modifier = Modifier.align(Alignment.TopStart)) {
            Column(
                Modifier.fillMaxWidth().background(TopScrim)
                    .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
                    .padding(start = 4.dp, end = 12.dp, top = 4.dp, bottom = 20.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    MinimizeButton(onMinimize)
                    Column(modifier = Modifier.weight(1f).padding(start = 4.dp, end = 8.dp)) {
                        NText(name, style = Nilaya.type.bodyStrong, color = White, maxLines = 1)
                        NText(status, style = Nilaya.type.meta, color = Dim, maxLines = 1)
                    }
                    lock()
                }
                warning?.let { NText(it, style = Nilaya.type.meta, color = Amber, modifier = Modifier.padding(start = 12.dp, top = 4.dp)) }
            }
        }
        AnimatedVisibility(
            controlsVisible, enter = fadeIn() + slideInVertically { it / 2 }, exit = fadeOut() + slideOutVertically { it / 2 },
            modifier = Modifier.align(Alignment.BottomCenter),
        ) {
            Box(
                Modifier.fillMaxWidth().background(BottomScrim)
                    .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal))
                    .padding(top = 24.dp, bottom = 20.dp),
                contentAlignment = Alignment.Center,
            ) {
                Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp)) {
                RecordPill(recording)
                CallBar {
                    BarButton(Glyph.Icon(NIcons.Flip), "Flip camera", onClick = onFlip)
                    BarButton(Glyph.Icon(if (camOn) NIcons.Video else NIcons.VideoOff), if (camOn) "Turn camera off" else "Turn camera on", selected = !camOn, onClick = onCamera)
                    BarButton(Glyph.Icon(if (micOn) NIcons.Mic else NIcons.MicOff), if (micOn) "Mute" else "Unmute", selected = !micOn, onClick = onMic)
                    BarButton(Glyph.Icon(audio.icon), "Audio: ${audio.name}", onClick = onAudio)
                    BarButton(Glyph.HangUp, "Hang up", fill = Red, onClick = onHangUp)
                }
                }
            }
        }
    }
}

/** Your own camera, small in a corner: drag it anywhere, and it settles in the nearest corner. */
@Composable
private fun BoxScope.SelfPip(content: @Composable BoxScope.() -> Unit, raised: Boolean = true, marked: Boolean = false) {
    val density = LocalDensity.current
    val margin = with(density) { 12.dp.toPx() }
    val bars = WindowInsets.safeDrawing
    val top = with(density) { (if (marked) 116.dp else if (raised) 68.dp else 12.dp).toPx() } + bars.getTop(density)
    val bottom = with(density) { (if (raised) 172.dp else 12.dp).toPx() } + bars.getBottom(density)
    var area by remember { mutableStateOf(IntSize.Zero) }
    var pip by remember { mutableStateOf(IntSize.Zero) }
    // Which corner (0 top-right, 1 top-left, 2 bottom-left, 3 bottom-right) and where a drag has it now.
    var corner by remember { mutableStateOf(0) }
    var drag by remember { mutableStateOf<Offset?>(null) }
    fun cornerAt(c: Int): Offset {
        val right = area.width - pip.width - margin
        val low = area.height - pip.height - bottom
        return when (c) {
            1 -> Offset(margin, top)
            2 -> Offset(margin, low)
            3 -> Offset(right, low)
            else -> Offset(right, top)
        }
    }
    val target = drag ?: cornerAt(corner)
    val x by animateFloatAsState(target.x, label = "pipX")
    val y by animateFloatAsState(target.y, label = "pipY")
    Box(
        Modifier.matchParentSize().onSizeChanged { area = it },
    )
    Box(
        modifier = Modifier
            .offset { if (drag != null) IntOffset(target.x.roundToInt(), target.y.roundToInt()) else IntOffset(x.roundToInt(), y.roundToInt()) }
            .fillMaxWidth(0.3f)
            .aspectRatio(3f / 4f)
            .onSizeChanged { pip = it }
            .clip(RoundedCornerShape(14.dp))
            .background(TileBg)
            .border(1.dp, Color(0x55FFFFFF), RoundedCornerShape(14.dp))
            .pointerInput(Unit) {
                detectDragGestures(
                    onDragStart = { drag = cornerAt(corner) },
                    onDragEnd = {
                        val at = drag ?: return@detectDragGestures
                        val left = at.x + pip.width / 2 < area.width / 2
                        val upper = at.y + pip.height / 2 < area.height / 2
                        corner = when {
                            upper && !left -> 0
                            upper && left -> 1
                            !upper && left -> 2
                            else -> 3
                        }
                        drag = null
                    },
                    onDragCancel = { drag = null },
                ) { change, amount ->
                    change.consume()
                    drag = (drag ?: cornerAt(corner)) + amount
                }
            }
            .semantics { contentDescription = "Your camera" },
        content = content,
    )
}

@Composable
private fun MinimizeButton(onMinimize: () -> Unit) {
    Box(
        modifier = Modifier.size(Nilaya.touch).clip(CircleShape)
            .clickable(role = Role.Button, onClickLabel = "Back to the chats", onClick = onMinimize),
        contentAlignment = Alignment.Center,
    ) { NIcon(NIcons.ChevDown, tint = White, description = "Back to the chats") }
}

/**
 * The moment after a call (§4.7 ca-ended): who it was with at 75%, "Call ended · 2:14", and Call again (when calls
 * are available), Message and Close as 64 dp buttons.
 */
@Composable
internal fun CallEndedLayout(
    name: String,
    words: String,
    avatar: @Composable () -> Unit,
    onCallAgain: (() -> Unit)? = null,
    onMessage: (() -> Unit)? = null,
    onClose: (() -> Unit)? = null,
    onLeaveMessage: (() -> Unit)? = null,
) {
    Column(
        modifier = Modifier.fillMaxSize().background(CallBg).windowInsetsPadding(WindowInsets.safeDrawing),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Box(modifier = Modifier.fillMaxWidth().padding(8.dp)) { if (onClose != null) MinimizeButton(onClose) else Spacer(Modifier.height(Nilaya.touch)) }
        Spacer(Modifier.height(72.dp))
        Column(modifier = Modifier.alpha(0.75f), horizontalAlignment = Alignment.CenterHorizontally) {
            avatar()
            NText(name, style = Nilaya.type.display, color = White, maxLines = 1, modifier = Modifier.padding(top = 24.dp, start = 24.dp, end = 24.dp))
            NText(words, style = Nilaya.type.bodyLarge.copy(textAlign = TextAlign.Center), color = Dim, modifier = Modifier.padding(top = 8.dp, start = 24.dp, end = 24.dp))
        }
        Spacer(Modifier.weight(1f))
        onLeaveMessage?.let {
            Pill(NIcons.Voicemail, "Leave a message", it)
            Spacer(Modifier.height(28.dp))
        }
        if (onCallAgain != null || onMessage != null || onClose != null) {
            Row(modifier = Modifier.padding(bottom = 40.dp), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                onCallAgain?.let { EndedButton(NIcons.Phone, "Call again", it) }
                onMessage?.let { EndedButton(NIcons.Chat, "Message", it) }
                onClose?.let { EndedButton(NIcons.Close, "Close", it) }
            }
        }
    }
}

@Composable
private fun EndedButton(icon: NIcons, label: String, onClick: () -> Unit) {
    Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.width(100.dp)) {
        Box(
            modifier = Modifier.size(64.dp).clip(CircleShape).background(TileBg)
                .clickable(role = Role.Button, onClickLabel = label, onClick = onClick)
                .semantics { contentDescription = label },
            contentAlignment = Alignment.Center,
        ) { NIcon(icon, tint = White, size = 26.dp) }
        NText(label, style = Nilaya.type.body.copy(textAlign = TextAlign.Center), color = Dim, maxLines = 1, modifier = Modifier.padding(top = 8.dp))
    }
}

/**
 * A group call as drawn: a grid (two people stacked, three or four in two columns), the speaker ringed, and the
 * group's name with how many are in it. No state of its own (also rendered on the computer for review).
 */
@Composable
internal fun <T> GroupCallLayout(
    title: String,
    status: String,
    warning: String?,
    lock: @Composable () -> Unit,
    tiles: List<T>,
    tile: @Composable (T, Modifier) -> Unit,
    micOn: Boolean,
    camOn: Boolean,
    audio: AudioRoute,
    canEnd: Boolean,
    onMinimize: () -> Unit,
    onMore: () -> Unit,
    onMic: () -> Unit,
    onCamera: () -> Unit,
    onFlip: () -> Unit,
    onAudio: () -> Unit,
    onHangUp: () -> Unit,
    recording: RecordingControls = RecordingControls(),
) {
    Column(modifier = Modifier.fillMaxSize().background(CallBg).windowInsetsPadding(WindowInsets.safeDrawing)) {
        Row(modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            MinimizeButton(onMinimize)
            Column(modifier = Modifier.weight(1f).padding(start = 4.dp, end = 8.dp)) {
                NText(title, style = Nilaya.type.bodyStrong, color = White, maxLines = 1)
                NText(status, style = Nilaya.type.meta, color = Dim, maxLines = 1)
            }
            lock()
            if (canEnd) {
                Box(
                    modifier = Modifier.size(Nilaya.touch).clip(CircleShape).clickable(role = Role.Button, onClickLabel = "More", onClick = onMore),
                    contentAlignment = Alignment.Center,
                ) { NIcon(NIcons.More, tint = White, description = "More") }
            }
        }
        warning?.let { NText(it, style = Nilaya.type.meta, color = Amber, modifier = Modifier.padding(horizontal = 16.dp)) }
        RecordingMark(recording, Modifier.padding(top = 4.dp, bottom = 4.dp))

        BoxWithConstraints(modifier = Modifier.weight(1f).fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp)) {
            val cols = when {
                tiles.size <= 2 && maxWidth < maxHeight -> 1
                tiles.size <= 4 -> 2
                else -> 3
            }
            val rows = tiles.chunked(cols)
            val tileHeight = if (rows.size <= 1) maxHeight else maxOf((maxHeight - 8.dp * (rows.size - 1)) / rows.size, 160.dp)
            val scroll = rememberScrollState()
            Column(modifier = Modifier.fillMaxSize().verticalScroll(scroll), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                rows.forEach { row ->
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                        row.forEach { t -> tile(t, Modifier.weight(1f).height(tileHeight)) }
                        repeat(cols - row.size) { Spacer(Modifier.weight(1f)) }
                    }
                }
            }
        }

        Column(
            modifier = Modifier.fillMaxWidth().padding(top = 4.dp, bottom = 16.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            RecordPill(recording, Modifier.padding(top = 8.dp))
            CallBar {
                BarButton(Glyph.Icon(if (micOn) NIcons.Mic else NIcons.MicOff), if (micOn) "Mute" else "Unmute", selected = !micOn, onClick = onMic)
                BarButton(Glyph.Icon(if (camOn) NIcons.Video else NIcons.VideoOff), if (camOn) "Turn camera off" else "Turn camera on", selected = !camOn, onClick = onCamera)
                if (camOn) BarButton(Glyph.Icon(NIcons.Flip), "Flip camera", onClick = onFlip)
                BarButton(Glyph.Icon(audio.icon), "Audio: ${audio.name}", onClick = onAudio)
                BarButton(Glyph.HangUp, "Hang up", fill = Red, onClick = onHangUp)
            }
        }
    }
}

/** An audio route as the picker shows it. */
internal data class AudioRoute(val icon: NIcons, val name: String, val meta: String)

internal fun audioRoute(d: AudioDevice?): AudioRoute = AudioRoute(audioIcon(d), audioName(d), d?.let(::audioMeta) ?: "")

/** The audio route picker's rows (phone, speaker, a Bluetooth headset…); [selected] is ticked. */
@Composable
internal fun AudioRoutes(routes: List<AudioRoute>, selected: Int, onPick: (Int) -> Unit) {
    routes.forEachIndexed { i, r ->
        NActionRow(r.icon, r.name + if (i == selected) " ✓" else "", r.meta) { onPick(i) }
    }
}

/** A participant's tile: [content] (their camera, or their picture), a ring while they speak, and their name. */
@Composable
internal fun TileFrame(label: String, muted: Boolean, speaking: Boolean, modifier: Modifier, content: @Composable BoxScope.() -> Unit) {
    val shape = RoundedCornerShape(16.dp)
    Box(
        modifier = modifier.clip(shape).background(Color(0xFF1B232D))
            .then(if (speaking) Modifier.border(3.dp, Nilaya.colors.accent, shape) else Modifier),
        contentAlignment = Alignment.Center,
    ) {
        content()
        Row(
            modifier = Modifier.align(Alignment.BottomStart).padding(8.dp).clip(RoundedCornerShape(8.dp))
                .background(Color(0x99000000)).padding(horizontal = 8.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            if (muted) NIcon(NIcons.MicOff, tint = White, size = 14.dp, description = "Muted")
            NText(label, style = Nilaya.type.meta, color = White, maxLines = 1)
        }
    }
}

private fun audioIcon(d: AudioDevice?): NIcons = when (d) {
    is AudioDevice.BluetoothHeadset -> NIcons.Bluetooth
    is AudioDevice.WiredHeadset -> NIcons.Headphones
    is AudioDevice.Earpiece -> NIcons.Phone
    else -> NIcons.Speaker
}

private fun audioName(d: AudioDevice?): String = when (d) {
    is AudioDevice.BluetoothHeadset -> d.name.ifBlank { "Bluetooth" }
    is AudioDevice.WiredHeadset -> "Headphones"
    is AudioDevice.Earpiece -> "Phone"
    is AudioDevice.Speakerphone -> "Speaker"
    else -> "Audio"
}

private fun audioMeta(d: AudioDevice): String = when (d) {
    is AudioDevice.BluetoothHeadset -> "Bluetooth headset"
    is AudioDevice.WiredHeadset -> "Wired headset"
    is AudioDevice.Earpiece -> "Hold the phone to your ear"
    else -> "Loudspeaker"
}

/** One participant: their camera, or their picture; a ring while they speak; their name. */
@Composable
private fun Tile(chat: Chat, conv: String, t: TileInfo, modifier: Modifier) {
    val store = chat.store
    val e = store.entry(conv)
    val member = t.addr?.let { a -> e?.let { store.memberOf(it, a) } }
    val track = videoOf(t)
    TileFrame(t.label, muted = !t.p.micOn, speaking = t.p.speaking, modifier = modifier) {
        if (track != null) {
            VideoView(chat, track, t.local && t.p.mirror, Modifier.fillMaxSize())
        } else {
            val name = member?.displayName?.ifBlank { null } ?: t.label
            PersonAvatar(name, member?.avatarUrl, member?.avatar, size = 88.dp)
        }
    }
}

/** A video track in a TextureView (it can sit under other Compose content and round its corners). */
@Composable
private fun VideoView(chat: Chat, track: VideoTrack, mirror: Boolean, modifier: Modifier) {
    val egl = chat.callManager.eglContext ?: return
    var view by remember { mutableStateOf<VideoTextureView?>(null) }
    AndroidView(
        factory = { ctx ->
            VideoTextureView(ctx).also {
                it.init(egl)
                view = it
            }
        },
        update = { it.setMirror(mirror) },
        onRelease = { it.release() },
        modifier = modifier,
    )
    val v = view
    DisposableEffect(track, v) {
        if (v != null) runCatching { track.addSink(v) }
        onDispose { if (v != null) runCatching { track.removeSink(v) } }
    }
}

/** Picture-in-picture: just the most interesting video (someone else's camera, else ours). */
@Composable
private fun PipView(chat: Chat) {
    val m = chat.callManager
    val rv by m.roomVersion.collectAsState()
    val s by m.state.collectAsState()
    val list = remember(rv, s.conv) { tiles(chat, s.conv) }
    val main = list.firstOrNull { !it.local && it.p.cameraOn } ?: list.firstOrNull { !it.local } ?: list.firstOrNull() ?: return
    PipLayout(recorded = s.recording != null) { Tile(chat, s.conv, main, Modifier.fillMaxSize().aspectRatio(3f / 4f).alpha(1f)) }
}

/** The small window: the video, and "Rec" on it while the call is recorded. */
@Composable
internal fun PipLayout(recorded: Boolean, content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize()) {
        content()
        if (recorded) Row(
            modifier = Modifier.align(Alignment.TopStart).padding(8.dp).clip(RoundedCornerShape(12.dp)).background(Color(0xFF450A0A)).padding(horizontal = 8.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            RecordDot(8.dp)
            NText("Rec", style = Nilaya.type.meta, color = White, maxLines = 1)
        }
    }
}
