package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.NIcon
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.background
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.core.state.ConnState
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCard
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NLockDot
import com.amolven.nilaya.ui.NLockPill
import com.amolven.nilaya.ui.NLockTone
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

// The lock's look (mobile-design SPEC.md §2.2, §3 LockPill and LockDot): each of the five levels has its own colours,
// icon and words. Which level applies, and why, is SecurityLock.kt's and core's business; this file only draws it.

/** The level's colours. */
val ConvLevel.tone: NLockTone
    get() = when (this) {
        ConvLevel.Local -> NLockTone.Local
        ConvLevel.Secure -> NLockTone.Secure
        ConvLevel.Platform -> NLockTone.Platform
        ConvLevel.Middleman -> NLockTone.Middleman
        ConvLevel.Compromised -> NLockTone.Compromised
    }

/** The account lock's colours: the same scale (secure, third party in the path, not secure). */
val LockState.tone: NLockTone
    get() = when (this) {
        LockState.Secure -> NLockTone.Secure
        LockState.ThirdParty -> NLockTone.Middleman
        LockState.NotSecure -> NLockTone.Compromised
    }

/** A conversation level's pill; [label] is what the header shows ("Unverified server" for an unpaired HFCP server). */
@Composable
fun ConvLevelPill(level: ConvLevel, modifier: Modifier = Modifier, label: String = level.label, large: Boolean = false, onClick: (() -> Unit)? = null) =
    NLockPill(level.tone, label, level.icon, modifier, large, onClick)

/** A conversation level's dot. */
@Composable
fun ConvLevelDot(level: ConvLevel, size: Dp = 40.dp, modifier: Modifier = Modifier) =
    NLockDot(level.tone, level.icon, modifier, size, description = level.label)

/** The account lock's pill. */
@Composable
fun AccountStatePill(state: LockState, modifier: Modifier = Modifier, large: Boolean = false, onClick: (() -> Unit)? = null) =
    NLockPill(state.tone, state.label, state.icon, modifier, large, onClick)

/** The account lock's dot. */
@Composable
fun AccountStateDot(state: LockState, size: Dp = 40.dp, modifier: Modifier = Modifier) =
    NLockDot(state.tone, state.icon, modifier, size, description = state.label)

/**
 * The chat list header's account lock (§3 TopAppBar, list header): a pill that opens the account lock's sheet; while
 * offline, a neutral "Offline" pill in its place.
 */
@Composable
fun AccountLockPill(chat: ChatHost, modifier: Modifier = Modifier) {
    val conn by chat.conn.collectAsState()
    val report = rememberSecurity(chat)
    var open by remember { mutableStateOf(false) }
    if (conn == ConnState.Offline && chat.store.ready) {
        NLockPill(NLockTone.Neutral, "Offline", NIcons.CloudOff, modifier)
        return
    }
    report ?: return
    AccountStatePill(report.state, modifier, onClick = { open = true })
    if (open) SecuritySheet(chat, report, onDismiss = { open = false })
}

/**
 * A lock sheet's layout (§3 Bottom sheet): content padding 8 24 16, the header (a 48 dp lock dot, a 14 dp gap, the
 * title in titleLarge), then [content] with 16 dp between parts, scrolling when tall.
 */
@Composable
fun LockSheetBody(dot: @Composable () -> Unit, title: String, content: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier = Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = 24.dp, end = 24.dp, top = 8.dp, bottom = 16.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        LockHeader(dot, title)
        content()
    }
}

/** A lock sheet's or dialog's header: the dot and the title. */
@Composable
fun LockHeader(dot: @Composable () -> Unit, title: String) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        dot()
        NText(title, style = Nilaya.type.title, modifier = Modifier.semantics { heading() })
    }
}

/**
 * A conversation's lock under its name in the chat header (§3 TopAppBar, chat): the pill for the worst of the
 * conversation's level and the account's connection. Tapping it opens the lock sheet.
 */
@Composable
fun ConvLockPill(chat: ChatHost, conv: Conversation, onLevels: (() -> Unit)? = null, modifier: Modifier = Modifier) {
    val report = rememberSecurity(chat)
    val view = convLockView(conv, report)
    var open by remember { mutableStateOf(false) }
    ConvLevelPill(view.level, modifier, label = view.label, onClick = { open = true })
    if (open) {
        SheetOverlay({ open = false }) {
            LockSheetFrame(
                onLevels = onLevels?.let { go -> { open = false; go() } },
                compromised = view.level == ConvLevel.Compromised, onDismiss = { open = false },
            ) { ConvSecurityContent(conv, report, chat.refusalThirdParty) }
        }
    }
}

/**
 * A lock sheet's frame (§3 Bottom sheet): padding 8 24 16, the content, then "About lock levels" (start-aligned text
 * button), or for a compromised chat "Not now" and the way to fix it, end-aligned.
 */
@Composable
fun LockSheetFrame(onLevels: (() -> Unit)?, compromised: Boolean = false, onDismiss: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier = Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = 24.dp, end = 24.dp, top = 8.dp, bottom = 16.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        content()
        if (compromised) {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End)) {
                if (onLevels != null) NButton("About lock levels", onClick = onLevels, style = NButtonStyle.Text)
                NButton("Not now", onClick = onDismiss, style = NButtonStyle.Primary)
            }
        } else if (onLevels != null) {
            NButton("About lock levels", onClick = onLevels, style = NButtonStyle.Text, modifier = Modifier.padding(start = 0.dp))
        } else {
            NButton("OK", onClick = onDismiss, style = NButtonStyle.Text, modifier = Modifier.align(Alignment.End))
        }
    }
}

/** The lock levels page (§4.5 `lk-levels`): an intro, then a card per level with its dot, words and pill(s). */
@Composable
fun LockLevelsScreen(nav: Nav) {
    Column(modifier = Modifier.fillMaxSize()) {
        NAppBar("Lock levels", onBack = { nav.pop() })
        LockLevelsContent()
    }
}

@Composable
fun LockLevelsContent() {
    Column(
        modifier = Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = 16.dp, end = 16.dp, bottom = 16.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        NText(
            "Every chat shows who could see its messages. Each level has its own colour, icon and words.",
            style = Nilaya.type.body, color = Nilaya.colors.muted, modifier = Modifier.padding(start = 4.dp, end = 4.dp, top = 4.dp, bottom = 12.dp),
        )
        ConvLevel.entries.forEach { level ->
            NCard {
                Row(horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                    ConvLevelDot(level, 40.dp)
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        NText(level.label, style = Nilaya.type.bodyLargeStrong)
                        NText(level.line, style = Nilaya.type.body, color = Nilaya.colors.muted)
                        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.padding(top = 2.dp)) {
                            ConvLevelPill(level)
                            if (level == ConvLevel.Platform) ConvLevelPill(level, label = UNVERIFIED)
                        }
                    }
                }
            }
        }
    }
}

/** The platform level's label for an unpaired HFCP server (ConvLock.label's wording). */
private const val UNVERIFIED = "Unverified server"

/** A path row in a lock sheet (§3 Bottom sheet): a 32 dp neutral icon circle, the name in 500, the detail under it. */
@Composable
fun PathRow(icon: NIcons, title: String, detail: String?) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Box(modifier = Modifier.size(32.dp).clip(CircleShape).background(if (Nilaya.colors.dark) Nilaya.colors.surface3 else Nilaya.colors.surface2), contentAlignment = Alignment.Center) {
            NIcon(icon, tint = Nilaya.colors.muted, size = 18.dp)
        }
        Column(modifier = Modifier.weight(1f)) {
            NText(title, style = Nilaya.type.bodyStrong, maxLines = 2)
            if (detail != null) NText(detail, style = Nilaya.type.meta, color = Nilaya.colors.muted)
        }
    }
}
