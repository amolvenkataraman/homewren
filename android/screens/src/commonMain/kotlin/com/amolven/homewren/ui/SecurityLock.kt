package com.amolven.homewren.ui

import com.amolven.homewren.core.thisDevice
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.unit.Dp
import com.amolven.homewren.core.api.ConvParty
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.has
import com.amolven.homewren.core.net.ThirdPartyWarnings
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.net.ConvLock
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.LockParty
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.core.net.SecurityReport
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.foundation.text.BasicText
import com.amolven.nilaya.ui.Nilaya

/** The lock's shape for each state: closed, with a warning mark, open. */
val LockState.icon: NIcons
    get() = when (this) {
        LockState.Secure -> NIcons.LkSecure
        LockState.ThirdParty -> NIcons.LkMiddleman
        LockState.NotSecure -> NIcons.LkCompromised
    }

/** Nilaya's success, warning and danger tokens. */
@Composable
fun LockState.tint(): Color = when (this) {
    LockState.Secure -> Nilaya.colors.success
    LockState.ThirdParty -> Nilaya.colors.warning
    LockState.NotSecure -> Nilaya.colors.danger
}

/** The signed-in session's lock, recomputed when the store, the allowlist, the certificates seen or a refusal change. */
@Composable
fun rememberSecurity(chat: ChatHost): SecurityReport? {
    val version by chat.store.version.collectAsState()
    val allowed by HostAllowlist.app.changes.collectAsState()
    val userCa by chat.userCaHosts.collectAsState()
    val tls by chat.tlsResult.collectAsState()
    val refusal = chat.refusal
    val saved = chat.host
    return remember(version, allowed, userCa, tls, refusal, saved) { chat.security() }
}

/**
 * The security lock (spec §5.4) for a top bar: its shape and TalkBack label say the state, its colour repeats it.
 * Tapping it opens the sheet that names every party in the path.
 */
@Composable
fun SecurityLockButton(chat: ChatHost, modifier: Modifier = Modifier) {
    val report = rememberSecurity(chat) ?: return
    var open by remember { mutableStateOf(false) }
    SecurityLockIcon(report.state, modifier, onClick = { open = true })
    if (open) SecuritySheet(chat, report, onDismiss = { open = false })
}

/** The lock as a pill with its label in words (the call screens, over dark backgrounds); tap for the sheet. */
@Composable
fun SecurityLockPill(chat: ChatHost, modifier: Modifier = Modifier) {
    val report = rememberSecurity(chat) ?: return
    var open by remember { mutableStateOf(false) }
    LockPill(report.state, modifier, onClick = { open = true })
    if (open) SecuritySheet(chat, report, onDismiss = { open = false })
}

/** The pill alone: lock shape, colour and label for [state]. */
@Composable
fun LockPill(state: LockState, modifier: Modifier = Modifier, onClick: () -> Unit = {}) =
    AccountStatePill(state, modifier, onClick = onClick)

/** The lock alone: shape, colour and TalkBack label for [state]; [onClick] opens the explanation. */
@Composable
fun SecurityLockIcon(state: LockState, modifier: Modifier = Modifier, onClick: () -> Unit = {}) {
    Box(
        modifier = modifier.size(Nilaya.touch).clip(CircleShape)
            .clickable(role = Role.Button, onClickLabel = "Show who is in the path", onClick = onClick),
        contentAlignment = Alignment.Center,
    ) { NIcon(state.icon, tint = state.tint(), description = "Security: ${state.label}") }
}

/** What the lock means right now, briefly: the state, who is in the path, and the server and media server with TLS. */
@Composable
fun SecuritySheet(chat: ChatHost, report: SecurityReport, onDismiss: () -> Unit) {
    SheetOverlay(onDismiss) {
        LockSheetFrame(onLevels = null, onDismiss = onDismiss) {
            val reach by chat.reach.collectAsState()
            SecurityContent(report, chat.refusalThirdParty, localAt = reach?.takeIf { it.local }?.at)
        }
    }
}

/** The sheet's body without the sheet (also rendered on the computer for review). */
@Composable
fun SecurityContent(report: SecurityReport, refusalThirdParty: Boolean = true, readMoreOpen: Boolean = false, localAt: String? = null) {
    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        val server = report.parties.firstOrNull { it.role == "server" }
        val detail = report.problems.joinToString("\n").ifBlank { null }
        when (report.state) {
            LockState.Secure -> SecureSummary(server?.host ?: "your server")
            LockState.ThirdParty ->
                if (report.tlsBlocked && report.warnings.isEmpty() && report.parties.none { it.userCa }) TlsBlockedSummary(server?.host ?: "your server")
                else if (report.warnings.isNotEmpty() && report.parties.none { it.userCa }) ThirdPartySheet(server?.host, report.warnings)
                else ThirdPartyInPath(report.warnings, report.parties.filter { it.userCa }, readMoreOpen)
            LockState.NotSecure -> {
                val refused = report.refusedHost
                when {
                    refused != null -> UntrustedThirdParty(refused, detail, readMoreOpen)
                    report.unencryptedHost == null && report.parties.all { it.secure } && (report.decrypting.isNotEmpty() || report.tlsBroken) ->
                        ReadableInPath(report.decrypting, report.problems.firstOrNull()?.takeIf { report.tlsBroken }, readMoreOpen)
                    else -> NotEncrypted(report.unencryptedHost ?: server?.host ?: "This server", detail, readMoreOpen)
                }
            }
        }
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            report.parties.filter { it.role != "media" }.forEach { PartyLine(NIcons.Server, it) }
            val media = report.parties.filter { it.role == "media" }
            if (media.isEmpty()) IconLine(NIcons.Phone, "Calls · off on this server", muted = true)
            media.forEach { PartyLine(NIcons.Phone, it) }
            localAt?.let { IconLine(NIcons.Home, "Connected directly to $it", muted = true) }
            report.tls?.let { TlsLine(it) }
        }
    }
}

/**
 * Amber in the account sheet (§4.9 lk-middleman): "You reach chat.alice.home through Tailscale", what the provider
 * can see in the amber words, one row per provider with what it carries, and that the operator chose it.
 */
@Composable
private fun ThirdPartySheet(own: String?, warnings: List<com.amolven.homewren.core.api.ThirdPartyWarning>) {
    val c = Nilaya.colors
    val byProvider = warnings.groupBy { it.provider ?: it.listed ?: it.host ?: "A third party" }
    val names = byProvider.keys.toList()
    val unknown = names.size == 1 && ThirdPartyWarnings.isUnknownVpn(names[0])
    if (unknown) LockHeading(LockState.ThirdParty, "Through an unknown VPN") else LockHeading(LockState.ThirdParty)
    BasicText(
        buildAnnotatedString {
            fun bold(t: String) = withStyle(SpanStyle(fontWeight = FontWeight.Medium)) { append(t) }
            append("You reach "); bold(own ?: "your server"); append(" through ")
            names.forEachIndexed { i, n -> if (i > 0) append(if (i == names.lastIndex) " and " else ", "); bold(n) }
            append(". ")
            append(if (unknown) "It may be your household's own. Whoever runs it" else if (names.size == 1) names[0] else "They")
            append(" can see metadata, but not messages: who talks, and when, but not what's said.")
        },
        style = Nilaya.type.bodyLarge.copy(color = c.fg),
    )
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        byProvider.forEach { (name, ws) ->
            val carries = ws.map { it.about }.distinct().map { if (it == "media") "calls" else if (it == "push") "notifications" else "messages" }.distinct()
            val host = ws.mapNotNull { it.host }.distinct().joinToString(", ")
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
                ConvLevelDot(ConvLevel.Middleman, 32.dp)
                Column(modifier = Modifier.weight(1f)) {
                    NText(name, style = Nilaya.type.bodyStrong, maxLines = 1)
                    NMeta(listOf(host, "carries " + carries.joinToString(" and ")).filter { it.isNotBlank() }.joinToString(" · "))
                }
            }
        }
    }
    NText("Your server's operator chose this. You can keep chatting; it's shown as a warning.", style = Nilaya.type.meta, color = c.muted)
}

/**
 * Amber because the phone's own TLS check was blocked: the server's signed statement of where TLS ends never arrived,
 * so this phone can't say nobody in between decrypts.
 */
@Composable
private fun TlsBlockedSummary(own: String) {
    LockHeading(LockState.ThirdParty)
    NText(
        "This $thisDevice couldn't check the connection to $own: the server's signed statement of where encryption ends " +
            "didn't arrive. Something in between may be hiding from the check. It's encrypted, but nothing vouches " +
            "that only your server can read it.",
        style = Nilaya.type.bodyLarge,
    )
    NText("If it stays like this, ask whoever runs your server.", style = Nilaya.type.meta, color = Nilaya.colors.muted)
}

/** The phone's own TLS check, and the server key's fingerprint to compare with the admin's screen. */
@Composable
private fun TlsLine(t: com.amolven.homewren.core.net.TlsResult) {
    val what = when (t.check) {
        com.amolven.homewren.core.net.TlsCheck.EndToEnd -> "TLS reaches your server unopened"
        com.amolven.homewren.core.net.TlsCheck.ProxyPin -> "TLS ends at your server's own proxy"
        com.amolven.homewren.core.net.TlsCheck.Terminated -> "TLS ends before your server"
        com.amolven.homewren.core.net.TlsCheck.KeyChanged -> "server key changed"
        com.amolven.homewren.core.net.TlsCheck.Unchecked -> if (t.blocked) "not checked, the statement was blocked" else "not checked"
    }
    val key = t.fingerprint?.let { " · key $it" + if (t.pin?.verified == true) " (verified)" else "" }.orEmpty()
    IconLine(NIcons.LkSecure, "Checked by this $thisDevice · $what$key", muted = true)
}

@Composable
private fun PartyLine(icon: NIcons, p: LockParty) {
    val tls = when {
        p.loopback -> "on this device (loopback, test mode)"
        !p.encrypted -> "not encrypted"
        p.userCa -> "encrypted, CA installed on this $thisDevice"
        else -> "encrypted"
    }
    PathRow(icon, if (p.role == "media") "Calls" else "Messages", "${p.host} · $tls")
}

// ---------------------------------------------------------------- a conversation's lock (five levels)

/** Each conversation level's shape: with a house, closed, with a link, with a warning mark, open. */
val ConvLevel.icon: NIcons
    get() = when (this) {
        ConvLevel.Local -> NIcons.LkLocal
        ConvLevel.Secure -> NIcons.LkSecure
        ConvLevel.Platform -> NIcons.LkPlatform
        ConvLevel.Middleman -> NIcons.LkMiddleman
        ConvLevel.Compromised -> NIcons.LkCompromised
    }

/**
 * A level's badge colours (fill, ink). Dark green is a solid fill, so it never reads as the pale green of Secure;
 * yellow and amber differ in hue as well as label and shape. Ink on fill is 5.3:1 or more in both themes.
 */
@Composable
fun ConvLevel.colors(): Pair<Color, Color> {
    val dark = Nilaya.colors.bg.luminance() < 0.5f
    return tone.bg(dark) to tone.fg(dark)
}

/** The level's lock in a round badge. */
@Composable
fun ConvLockBadge(level: ConvLevel, size: Dp = 32.dp, description: String? = null) {
    val (fill, ink) = level.colors()
    Box(modifier = Modifier.size(size).clip(CircleShape).background(fill), contentAlignment = Alignment.Center) {
        NIcon(level.icon, tint = ink, size = size * 0.56f, description = description)
    }
}

/** What a conversation's header shows: its level against the account's connection, and the label to use. */
data class ConvLockView(val level: ConvLevel, val label: String, val fromAccount: Boolean)

fun convLockView(conv: Conversation, report: SecurityReport?): ConvLockView {
    val level = ConvLock.effective(conv, report?.state)
    val fromAccount = ConvLock.fromAccount(conv, report?.state)
    return ConvLockView(level, if (fromAccount) level.label else ConvLock.label(level, conv.security?.parties.orEmpty()), fromAccount)
}

/**
 * A conversation's lock in its top bar: the worst of the conversation's level (`security`, five levels) and the
 * account's connection. Its shape and TalkBack label say the level; tapping it opens the sheet.
 */
@Composable
fun ConvLockButton(chat: ChatHost, conv: Conversation, modifier: Modifier = Modifier) {
    val report = rememberSecurity(chat)
    val view = convLockView(conv, report)
    var open by remember { mutableStateOf(false) }
    Box(
        modifier = modifier.size(Nilaya.touch).clip(CircleShape)
            .clickable(role = Role.Button, onClickLabel = "Show who is in the path") { open = true },
        contentAlignment = Alignment.Center,
    ) { ConvLockBadge(view.level, description = "Security: ${view.label}") }
    if (open) {
        SheetOverlay({ open = false }) {
            LockSheetFrame(onLevels = null, onDismiss = { open = false }) { ConvSecurityContent(conv, report, chat.refusalThirdParty) }
        }
    }
}

/**
 * The conversation lock's sheet without the sheet (also rendered on the computer), as §4.9's lk-* screens: the
 * level, a lead that names who can see what, then the path (your server, the parties the server names with their
 * own levels, calls, the people), and a footnote. When the account's connection is what sets the level (amber,
 * red), its own explanation comes first.
 */
@Composable
fun ConvSecurityContent(conv: Conversation, report: SecurityReport?, refusalThirdParty: Boolean = true, readMoreOpen: Boolean = false) {
    val view = convLockView(conv, report)
    val parties = conv.security?.parties.orEmpty()
    val c = Nilaya.colors
    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        if (view.fromAccount && report != null) {
            SecurityContent(report, refusalThirdParty, readMoreOpen)
            if (parties.isNotEmpty()) ConvParties(parties)
            return@Column
        }
        val own = report?.parties?.firstOrNull { it.role == "server" }?.host
        val media = report?.parties?.firstOrNull { it.role == "media" }
        val people = conv.members.size
        LockHeader({ ConvLevelDot(view.level, 48.dp) }, view.label)
        BasicText(convLead(view.level, own, parties), style = Nilaya.type.bodyLarge.copy(color = c.fg))
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            when (view.level) {
                ConvLevel.Local -> {
                    report?.parties?.filter { it.role != "media" }?.forEach { PartyLine(NIcons.Server, it) }
                    media?.let { PartyLine(NIcons.Phone, it) }
                    PathRow(NIcons.People, if (people == 1) "1 person" else "$people people", "All on your server")
                }
                else -> {
                    if (own != null) {
                        val gateway = parties.firstOrNull { it.kind == "network" || it.kind == "bridge" }?.let { " · ${networkWord(it)} gateway" }.orEmpty()
                        PartyRow(ConvLevel.Local, own, "Your server$gateway")
                    }
                    ConvParties(parties)
                    if (view.level == ConvLevel.Secure && conv.has(com.amolven.homewren.core.api.Feature.Calls)) {
                        PathRow(NIcons.Phone, "Calls", "Directly between the two servers · encrypted")
                    }
                }
            }
        }
        convFootnote(view.level, view.label)?.let { NText(it, style = Nilaya.type.meta, color = c.muted) }
    }
}

/** "XMPP" for a party on jabber.org reached through the XMPP gateway; else its kind as written. */
private fun networkWord(p: ConvParty): String = when {
    p.kind == "bridge" -> "bridge"
    else -> "XMPP".takeIf { p.why.contains("XMPP", ignoreCase = true) } ?: "Matrix".takeIf { p.why.contains("Matrix", ignoreCase = true) } ?: "network"
}

/** The sheet's lead: who can see this chat's messages, with the servers named in bold. */
private fun convLead(level: ConvLevel, own: String?, parties: List<ConvParty>) = buildAnnotatedString {
    fun bold(s: String) = withStyle(SpanStyle(fontWeight = FontWeight.Medium)) { append(s) }
    val ofLevel = parties.filter { it.level == level.wire }
    when (level) {
        ConvLevel.Local -> {
            append("Everyone in this chat is on ")
            if (own != null) { bold(own); append(", your household's server") } else append("your household's server")
            append(". Messages never leave it.")
        }
        ConvLevel.Secure -> {
            val n = parties.count { it.level == ConvLevel.Secure.wire }
            append(if (n <= 1) "Messages go to your server and to one server you paired with and verified." else "Messages go to your server and to $n servers you paired with and verified.")
        }
        ConvLevel.Platform -> {
            val p = ofLevel.firstOrNull()
            if (p?.host != null) {
                append("Messages here also go to "); bold(p.host!!)
                val word = networkWord(p)
                append(if (word == "network" || word == "bridge") ", another network." else ", an $word server.")
                append(" Its operators can see who talks to whom and when, and Chat can't check what they keep.")
            } else append(level.line)
        }
        ConvLevel.Middleman -> {
            val p = ofLevel.firstOrNull()
            val behind = parties.firstOrNull { it.level != level.wire && it.host != null }?.host
            if (p != null && behind != null) {
                append("You reach "); bold(behind); append(" through "); bold(p.name.ifBlank { p.host.orEmpty() }); append(". ")
                append("${p.name.ifBlank { "It" }} can see metadata, but not messages: who talks, and when, but not what's said.")
            } else append(level.line)
        }
        ConvLevel.Compromised -> {
            val p = ofLevel.firstOrNull()
            if (p?.host != null && p.why.isNotBlank()) {
                bold(p.host!!); append(": "); append(p.why.replaceFirstChar { it.lowercase() }.removeSuffix("."))
                append(". Someone may be pretending to be it, so Chat stopped sending.")
            } else append(level.line)
        }
    }
}

private fun convFootnote(level: ConvLevel, label: String): String? = when (level) {
    ConvLevel.Platform -> "An HFCP server you haven't paired with shows the same colour as “Unverified server”."
    ConvLevel.Middleman -> "Whoever runs that server chose this. You can keep chatting; it's shown as a warning."
    ConvLevel.Compromised -> "Ask whoever runs that server whether it was rebuilt. If it was, pair again."
    else -> null
}

/** One server in the path: its level's dot, its name, and what it is. */
@Composable
private fun PartyRow(level: ConvLevel, title: String, meta: String) {
    Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
        ConvLevelDot(level, 32.dp)
        Column(modifier = Modifier.weight(1f)) {
            NText(title, maxLines = 2, style = Nilaya.type.bodyStrong)
            NMeta(meta)
        }
    }
}

/** The parties the server names for a conversation, each with its own small lock and why. */
@Composable
private fun ConvParties(parties: List<ConvParty>) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        parties.forEach { p ->
            val level = ConvLevel.of(p.level) ?: ConvLevel.Platform
            val title = p.host?.ifBlank { null } ?: p.name.ifBlank { level.label }
            val meta = listOf(p.name.takeIf { it.isNotBlank() && it != title }, p.why.ifBlank { null }?.removeSuffix("."))
                .filterNotNull().joinToString(" · ").ifBlank { level.label }
            PartyRow(level, title, meta)
        }
    }
}
