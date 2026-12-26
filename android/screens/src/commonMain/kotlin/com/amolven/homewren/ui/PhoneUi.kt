package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.amolven.homewren.core.api.AdminUser
import com.amolven.homewren.core.api.Bridge
import com.amolven.homewren.core.api.BridgeLine
import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.Line
import com.amolven.homewren.core.api.LineUse
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.core.api.Transcript
import com.amolven.homewren.core.api.userMessage
import com.amolven.nilaya.ui.NActionRow
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NChevron
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch

// Phone numbers in the app, through a bridge (spec §10.11; web: components/Phone.tsx):
//   - DialPadScreen: call a number;
//   - CallsOnlyBar: instead of the composer in a chat that only carries calls;
//   - VoiceMessageRow: a voicemail or other audio file, played in the chat;
//   - LinePeople and LineUsage: who may call from a line (admins add, the owner removes), and how much they used it;
//   - SharedLines: Settings, for lines other people let me call from.
// Words and rules are core's (Phone.kt).

private val KEYS = listOf(
    "1" to "", "2" to "ABC", "3" to "DEF", "4" to "GHI", "5" to "JKL", "6" to "MNO",
    "7" to "PQRS", "8" to "TUV", "9" to "WXYZ", "*" to "", "0" to "+", "#" to "",
)

/** The twelve keys, on the app's background or (with [onDark]) over a call. */
@Composable
fun DialKeys(onKey: (String) -> Unit, modifier: Modifier = Modifier, onDark: Boolean = false) {
    val c = Nilaya.colors
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(12.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        KEYS.chunked(3).forEach { row ->
            Row(horizontalArrangement = Arrangement.spacedBy(24.dp)) {
                row.forEach { (k, letters) ->
                    Column(
                        modifier = Modifier.size(68.dp).clip(CircleShape).background(if (onDark) Color(0x1FFFFFFF) else c.surface2)
                            .clickable(role = Role.Button) { onKey(k) }
                            .semantics(mergeDescendants = true) { contentDescription = when (k) { "*" -> "Star"; "#" -> "Pound"; else -> k } },
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.Center,
                    ) {
                        NText(k, style = Nilaya.type.heading, color = if (onDark) Color.White else c.fg, maxLines = 1)
                        if (letters.isNotEmpty()) NText(letters, style = Nilaya.type.label.copy(fontSize = 10.sp, lineHeight = 12.sp), color = if (onDark) Color(0x99FFFFFF) else c.muted, maxLines = 1)
                    }
                }
            }
        }
    }
}

/** Which of [lines] a call goes from: whose each is, and why one can't be used. */
@Composable
fun LinePicker(lines: List<Line>, name: (String) -> String, onDismiss: () -> Unit, onPick: (Line) -> Unit) {
    SheetOverlay(onDismiss = onDismiss) {
        NText("Call from", style = Nilaya.type.title, modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
        lines.forEach { l -> NActionRow(NIcons.Phone, l.label, Phone.lineNote(l, name), enabled = l.available) { onPick(l) } }
    }
}

/**
 * Call a number (§10.11): the pad, the line to call from, and Call. [open] opens the chat with that number through my
 * bridge or the shared line and answers its id; [onCall] then starts the call there.
 */
@Composable
fun DialPadScreen(
    chat: ChatHost,
    nav: Nav,
    onCall: (conv: String, line: String) -> Unit,
    initial: String = "",
    open: suspend (String) -> String = { chat.bridgeAccess!!.open(it) },
) {
    val store = chat.store
    val version by store.version.collectAsState()
    val lines = remember(version) { store.lines.filter { it.net == Phone.TEL } }
    var typed by rememberSaveable { mutableStateOf(initial) }
    var lineId by rememberSaveable { mutableStateOf<String?>(null) }
    var choosing by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val from = lines.firstOrNull { it.id == lineId } ?: lines.firstOrNull { it.available } ?: lines.firstOrNull()
    val number = Phone.parse(typed)
    val emergency = Phone.isEmergency(typed)
    val c = Nilaya.colors
    LaunchedEffect(Unit) { chat.session?.loadLines() }

    fun call() {
        val n = number ?: return
        val l = from ?: return
        busy = true
        error = null
        scope.launch {
            try {
                onCall(open("${Phone.TEL}/$n"), l.id)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = Bridges.openError(e, "Phone").message
            } finally {
                busy = false
            }
        }
    }

    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.TopCenter) {
        Column(modifier = Modifier.widthIn(max = 480.dp).fillMaxSize()) {
            NAppBar("Call a number", onBack = { nav.pop() })
            Column(
                modifier = Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Row(modifier = Modifier.fillMaxWidth().padding(top = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.size(48.dp))
                    NText(
                        typed.ifEmpty { "Phone number" }, style = Nilaya.type.heading.copy(textAlign = TextAlign.Center),
                        color = if (typed.isEmpty()) c.muted else c.fg, maxLines = 1,
                        modifier = Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite },
                    )
                    if (typed.isNotEmpty()) NIconButton(NIcons.Back, "Delete the last digit", onClick = { typed = typed.dropLast(1) }, tint = c.muted)
                    else Box(Modifier.size(48.dp))
                }
                NText(
                    when {
                        emergency -> Phone.EMERGENCY_TEXT
                        number != null -> Phone.pretty(number)
                        else -> "Outside Canada and the US, start with +"
                    },
                    style = Nilaya.type.body.copy(textAlign = TextAlign.Center), color = if (emergency) c.danger else c.muted,
                    modifier = Modifier.padding(top = 4.dp, bottom = 16.dp),
                )
                DialKeys({ k -> if (typed.length < 32) typed = if (k == "0" && typed.isEmpty()) "+" else typed + k })
                from?.let { l ->
                    val shape = RoundedCornerShape(12.dp)
                    Row(
                        modifier = Modifier.padding(top = 16.dp).fillMaxWidth().clip(shape).background(c.surface).border(1.dp, c.border, shape)
                            .then(if (lines.size > 1) Modifier.clickable(role = Role.Button, onClickLabel = "Choose which number to call from") { choosing = true } else Modifier)
                            .padding(horizontal = 16.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(Modifier.weight(1f)) {
                            NText("From ${l.label}", style = Nilaya.type.bodyStrong, maxLines = 1)
                            NMeta(Phone.lineNote(l, store::personName))
                        }
                        if (lines.size > 1) NChevron()
                    }
                    if (!l.own) NMeta(Phone.usageNotice(l, store::personName), modifier = Modifier.padding(top = 8.dp))
                }
                error?.let { NBanner(it, modifier = Modifier.padding(top = 12.dp), tone = NTone.Danger) }
            }
            NButton(
                if (busy) "Opening…" else "Call", onClick = ::call, icon = NIcons.Phone, enabled = number != null && from?.available == true && !busy,
                modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 12.dp),
            )
            NMeta("Not for emergencies: use a phone for 911.", modifier = Modifier.align(Alignment.CenterHorizontally).padding(top = 8.dp, bottom = 16.dp))
        }
    }
    if (choosing) LinePicker(lines, store::personName, onDismiss = { choosing = false }) { lineId = it.id; choosing = false }
}

/** Instead of the composer, in a chat that only carries calls. [line]: the one I may still call from, if any. */
@Composable
fun CallsOnlyBar(line: Line?, name: (String) -> String, modifier: Modifier = Modifier) {
    Column(
        modifier = Modifier.fillMaxWidth().background(Nilaya.colors.surface).then(modifier).padding(horizontal = 16.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        NText("Calls only", style = Nilaya.type.bodyStrong)
        NMeta(
            if (line != null) "You can call from ${line.label}, but not text. ${Phone.usageNotice(line, name)}"
            else "You can’t call from here any more. Your call log stays.",
        )
    }
}

// ------------------------------------------------------------------------------------------------ voicemail

/** Plays one audio file at a time; the app provides it, since playing sound is the platform's. */
interface VoicePlayer {
    /** What is loaded: the file's id, where it is, how long it is; [error] when it couldn't be played. */
    data class Now(
        val id: String = "", val playing: Boolean = false, val loading: Boolean = false,
        val atMs: Long = 0, val lengthMs: Long = 0, val error: Boolean = false,
    )

    val now: StateFlow<Now>
    /** Plays or pauses [file]. */
    fun toggle(file: FileRef)
    /** Moves to [fraction] (0 to 1) of [file], when it is the one loaded. */
    fun seek(file: FileRef, fraction: Float)
}

val LocalVoicePlayer = staticCompositionLocalOf<VoicePlayer?> { null }

/** A dot in a ring: a call recording. */
@Composable
internal fun RecordGlyph(tint: Color) {
    Box(Modifier.size(16.dp).border(1.5.dp, tint, CircleShape), contentAlignment = Alignment.Center) { Box(Modifier.size(7.dp).clip(CircleShape).background(tint)) }
}

/** A voicemail ([seconds] long, as the server says) or another audio file: play, where it is, how long. */
@Composable
fun VoiceMessageRow(f: FileRef, seconds: Int?, voicemail: Boolean, fg: Color, onOut: Boolean, recording: Boolean = false, onFailed: () -> Unit = {}) {
    val c = Nilaya.colors
    val player = LocalVoicePlayer.current
    val now = player?.now?.collectAsState()?.value?.takeIf { it.id == f.id } ?: VoicePlayer.Now()
    // Its signed address may have run out: a fresh one is there when the person tries again (§6.6).
    LaunchedEffect(now.error) { if (now.error) onFailed() }
    val length = now.lengthMs.takeIf { it > 0 } ?: f.durationMs ?: ((seconds ?: 0) * 1000L)
    val fraction = if (length > 0) (now.atMs.toFloat() / length).coerceIn(0f, 1f) else 0f
    val what = if (voicemail) "voicemail" else if (recording) "call recording" else "audio"
    var width by remember { mutableStateOf(1) }
    Row(
        modifier = Modifier.widthIn(min = 240.dp).padding(horizontal = 10.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(
            modifier = Modifier.size(48.dp).clip(CircleShape).background(if (onOut) Color.Black.copy(alpha = 0.14f) else c.accent)
                .clickable(role = Role.Button, onClickLabel = if (now.playing) "Pause" else "Play") { player?.toggle(f) }
                .semantics { contentDescription = if (now.playing) "Pause $what" else "Play $what" },
            contentAlignment = Alignment.Center,
        ) { NIcon(if (now.playing) NIcons.Pause else NIcons.Play, tint = if (onOut) fg else c.accentFg, size = 24.dp, filled = true) }
        Column(modifier = Modifier.weight(1f, fill = false).widthIn(min = 150.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (voicemail) NIcon(NIcons.Voicemail, tint = fg, size = 18.dp)
                if (recording) RecordGlyph(fg)
                NText(if (voicemail) "Voicemail" else if (recording) "Call recording" else f.name ?: "Audio", style = Nilaya.type.bodyStrong, color = fg, maxLines = 1, modifier = Modifier.weight(1f))
                val at = if (now.playing || now.atMs > 0) Phone.length((now.atMs / 1000).toInt()) + " / " else ""
                NText(at + Phone.length(((length + 500) / 1000).toInt()), style = Nilaya.type.meta, color = fg.copy(alpha = 0.85f), maxLines = 1)
            }
            Box(
                modifier = Modifier.fillMaxWidth().height(20.dp).onSizeChanged { width = it.width.coerceAtLeast(1) }
                    .pointerInput(f.id) {
                        awaitPointerEventScope {
                            while (true) {
                                val p = awaitPointerEvent().changes.firstOrNull() ?: continue
                                if (!p.pressed) continue
                                player?.seek(f, (p.position.x / width).coerceIn(0f, 1f))
                                p.consume()
                            }
                        }
                    },
                contentAlignment = Alignment.CenterStart,
            ) {
                Box(Modifier.fillMaxWidth().height(4.dp).clip(CircleShape).background(fg.copy(alpha = 0.25f)))
                Box(Modifier.fillMaxWidth(fraction).height(4.dp).clip(CircleShape).background(if (onOut) fg else c.accent))
            }
            if (now.loading) NText("Loading…", style = Nilaya.type.meta, color = fg.copy(alpha = 0.85f))
            if (now.error) NText("Couldn’t play it. Try again.", style = Nilaya.type.meta, color = if (onOut) fg else c.danger)
        }
    }
}

/**
 * What was said in a voicemail or recording ([Transcript], §6.9), under the player: words are often misheard, so it
 * never stands alone, and a screen reader hears where it comes from.
 */
@Composable
fun TranscriptText(t: Transcript, fg: Color, onOut: Boolean) {
    if (t.text.isBlank()) return
    var all by remember(t.text) { mutableStateOf(false) }
    val long = t.text.length > TRANSCRIPT_SHORT
    Column(Modifier.widthIn(max = 320.dp).padding(start = 12.dp, end = 12.dp, bottom = 8.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        NText(
            t.text, style = Nilaya.type.body, color = fg, maxLines = if (long && !all) 6 else Int.MAX_VALUE,
            modifier = Modifier.semantics { contentDescription = "What was said, written down automatically: ${t.text}" },
        )
        if (long) NText(
            if (all) "Show less" else "Show all", style = Nilaya.type.bodyStrong, color = if (onOut) fg else Nilaya.colors.accent,
            modifier = Modifier.heightIn(min = 44.dp).clickable(role = Role.Button) { all = !all }.wrapContentHeight(),
        )
    }
}

private const val TRANSCRIPT_SHORT = 320

// ------------------------------------------------------------------------------------------------ settings and admin

/** What the line cards can do; null [add] for the owner, who can only remove. */
class LineActions(
    val remove: suspend (line: BridgeLine, addr: String) -> Unit,
    val usage: suspend () -> List<LineUse>,
    val add: (suspend (line: BridgeLine, addr: String, minutesPerDay: Int?) -> Unit)? = null,
    val people: suspend () -> List<AdminUser> = { emptyList() },
)

/** Who may call from each of [b]'s lines, and what was used. Changes run through [actions], then [onChanged]. */
@Composable
fun LinePeople(b: Bridge, name: (String) -> String, actions: LineActions, onChanged: suspend () -> Unit) {
    if (b.lines.isEmpty()) return
    if (!b.allowCalls) {
        if (actions.add == null) NMeta("An admin must allow this bridge to carry calls before it can.")
        return
    }
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var removing by remember { mutableStateOf<Pair<BridgeLine, String>?>(null) }
    var adding by remember { mutableStateOf<BridgeLine?>(null) }
    val c = Nilaya.colors
    val admin = actions.add != null
    fun run(block: suspend () -> Unit) {
        busy = true
        error = null
        scope.launch {
            try {
                block()
                onChanged()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = e.userMessage("your server")
            } finally {
                busy = false
            }
        }
    }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        error?.let { NBanner(it, tone = NTone.Danger) }
        b.lines.forEach { l ->
            Column(
                modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(c.surface2).padding(horizontal = 12.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                NText(l.label, style = Nilaya.type.bodyStrong)
                val whose = if (admin) "Incoming calls and all texts are ${b.owner?.let(name) ?: "its owner"}’s." else "Incoming calls and all texts are yours."
                NMeta("$whose People here can only call from it, and take calls transferred to them.")
                l.people.forEach { p ->
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        PersonAvatar(name(p.addr), null, null, size = 32.dp, key = p.addr)
                        Column(Modifier.weight(1f)) {
                            NText(name(p.addr), style = Nilaya.type.bodyStrong, maxLines = 1)
                            NMeta("Calls only" + (p.minutesPerDay?.takeIf { it > 0 }?.let { " · up to $it min a day" } ?: ""))
                        }
                        NIconButton(NIcons.Close, "Remove ${name(p.addr)} from ${l.label}", onClick = { removing = l to p.addr }, enabled = !busy, tint = c.muted)
                    }
                }
                if (admin) NButton("Let someone call from it", onClick = { adding = l }, style = NButtonStyle.Text, icon = NIcons.PersonAdd, compact = true, enabled = !busy)
                else if (l.people.isEmpty()) NMeta("Only you. An admin can let others call from it.")
            }
        }
        LineUsage(b.lines, name, actions.usage)
    }
    removing?.let { (l, addr) ->
        NDialog(onDismiss = { removing = null }, title = "Stop ${name(addr)} calling from ${l.label}?") {
            NMeta("It applies at once: a call they have on this number ends.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { removing = null }, style = NButtonStyle.Text)
                NButton("Remove", onClick = { removing = null; run { actions.remove(l, addr) } }, style = NButtonStyle.Danger)
            }
        }
    }
    adding?.let { l ->
        AddLinePerson(b, l, name, actions.people, onDismiss = { adding = null }) { addr, limit -> adding = null; run { actions.add!!(l, addr, limit) } }
    }
}

/** Admin: picks someone who may call from [l], with an optional daily limit. */
@Composable
fun AddLinePerson(
    b: Bridge, l: BridgeLine, name: (String) -> String, people: suspend () -> List<AdminUser>, onDismiss: () -> Unit, onAdd: (String, Int?) -> Unit,
) {
    var list by remember { mutableStateOf<List<AdminUser>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var who by remember { mutableStateOf<String?>(null) }
    var limit by remember { mutableStateOf("") }
    LaunchedEffect(Unit) {
        try {
            list = people().filter { u -> !u.disabled && u.kind == "person" && u.addr != b.owner && l.people.none { it.addr == u.addr } }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.userMessage("your server")
        }
    }
    val minutes = limit.toIntOrNull()
    val bad = limit.isNotEmpty() && (minutes == null || minutes !in 1..1440)
    NDialog(onDismiss = onDismiss, title = "Who can call from ${l.label}?") {
        error?.let { NBanner(it, tone = NTone.Danger) }
        if (list?.isEmpty() == true) NMeta("Everyone here already can.")
        list?.forEach { u ->
            // Calls to other networks need an open reach (§6.10).
            val low = u.reach != null && u.reach != "open"
            NListRow(
                u.displayName.ifBlank { u.addr }, meta = if (low) "Their reach is too low" else "@${u.addr}", enabled = !low,
                leading = { PersonAvatar(u.displayName.ifBlank { u.addr }, null, null, size = 32.dp, key = u.addr) },
                trailing = if (who == u.addr) { { NIcon(NIcons.Check, tint = Nilaya.colors.accent) } } else null,
                onClick = if (low) null else { { who = u.addr } },
            )
        }
        NTextField(
            limit, { limit = it.filter(Char::isDigit).take(4) }, label = "Minutes a day", placeholder = "No limit", keyboardType = KeyboardType.Number,
            error = if (bad) "1 to 1440 minutes" else null, modifier = Modifier.padding(top = 8.dp),
        )
        NMeta("They are told that ${b.owner?.let(name) ?: "the owner"} and the admins see how much they use it, and that the numbers they call aren’t shown here but can be found by whoever runs the phone bridge, and are on the phone company’s bill.", modifier = Modifier.padding(top = 8.dp))
        NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
            NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
            NButton("Allow calls", onClick = { who?.let { onAdd(it, minutes) } }, enabled = who != null && !bad)
        }
    }
}

/** The last 30 days, asked for when opened: who used which line, for how long, at what cost; without the numbers. */
@Composable
fun LineUsage(lines: List<BridgeLine>, name: (String) -> String, load: suspend () -> List<LineUse>, initiallyOpen: Boolean = false) {
    var open by remember { mutableStateOf(initiallyOpen) }
    var rows by remember { mutableStateOf<List<LineUse>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(open) {
        if (!open) return@LaunchedEffect
        try {
            rows = Phone.sumUsage(load())
            error = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.userMessage("your server")
        }
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth().height(48.dp).clickable(role = Role.Button, onClickLabel = if (open) "Hide" else "Show") { open = !open },
            verticalAlignment = Alignment.CenterVertically,
        ) {
            NText("Usage in the last 30 days", style = Nilaya.type.bodyStrong, modifier = Modifier.weight(1f))
            NIcon(if (open) NIcons.ChevUp else NIcons.ChevDown, tint = Nilaya.colors.muted, size = 20.dp)
        }
        if (open) {
            val list = rows
            error?.let { NBanner(it, tone = NTone.Danger) }
            if (list == null && error == null) NMeta("Loading…")
            if (list?.isEmpty() == true) NMeta("No calls.")
            list?.forEach { r ->
                Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Column(Modifier.weight(1f)) {
                        NText(name(r.addr), style = Nilaya.type.body, maxLines = 1)
                        if (lines.size > 1) NMeta(lines.firstOrNull { it.id == r.line }?.label ?: r.line, maxLines = 1)
                    }
                    Column(horizontalAlignment = Alignment.End) {
                        NText("${r.calls} ${if (r.calls == 1) "call" else "calls"} · ${Phone.minutes(r.seconds)}", style = Nilaya.type.body, maxLines = 1)
                        Phone.costText(r.cost, r.currency).takeIf { it.isNotEmpty() }?.let { NMeta(it, maxLines = 1) }
                    }
                }
            }
            NMeta("Costs are estimates; the phone company’s bill decides.")
        }
    }
}

/** Settings › Bridges: other people's numbers I may call from, what they see, and my own use. */
@Composable
fun SharedLines(lines: List<Line>, name: (String) -> String, usage: suspend () -> List<LineUse>) {
    val shared = lines.filter { !it.own }
    if (shared.isEmpty()) return
    SectionHeader("Numbers you can call from")
    shared.forEach { l ->
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            NText(l.label, style = Nilaya.type.bodyLargeStrong)
            NText(Phone.lineNote(l, name), style = Nilaya.type.body, color = Nilaya.colors.muted)
            NMeta(Phone.usageNotice(l, name), modifier = Modifier.padding(top = 4.dp))
        }
    }
    Box(Modifier.padding(horizontal = 16.dp)) { LineUsage(emptyList(), name, usage) }
}
