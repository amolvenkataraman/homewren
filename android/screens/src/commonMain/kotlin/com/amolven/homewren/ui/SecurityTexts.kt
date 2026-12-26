package com.amolven.homewren.ui

import com.amolven.homewren.core.thisDevice
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.ThirdPartyWarning
import com.amolven.homewren.core.net.LockParty
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.core.net.ThirdPartyWarnings
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

/*
 * The security texts, kept brief (the owner's rule: one or two short lines, the rest behind "Read more"). Red never
 * names big tech or the list's category in visible text; that detail is the last, muted line under "Read more".
 */

/** "Read more" / "Show less", announced as a button with its expanded state; [content] shows when open. */
@Composable
fun ReadMore(initiallyOpen: Boolean = false, content: @Composable ColumnScope.() -> Unit) {
    var open by rememberSaveable { mutableStateOf(initiallyOpen) }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(
            modifier = Modifier
                .clickable(role = Role.Button, onClickLabel = if (open) "Show less" else "Read more") { open = !open }
                .semantics { stateDescription = if (open) "Expanded" else "Collapsed" }
                .padding(vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            NText(if (open) "Show less" else "Read more", color = Nilaya.colors.accent)
            NIcon(if (open) NIcons.ChevUp else NIcons.ChevDown, tint = Nilaya.colors.accent, size = 18.dp)
        }
        if (open) Column(verticalArrangement = Arrangement.spacedBy(10.dp), content = content)
    }
}

/** One short line with a small icon in front. */
@Composable
fun IconLine(icon: NIcons, text: String, tint: Color = Nilaya.colors.muted, muted: Boolean = false) {
    Row(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.Top) {
        NIcon(icon, tint = tint, size = 18.dp, modifier = Modifier.padding(top = 2.dp))
        if (muted) NMeta(text) else NText(text)
    }
}

/** The lock and its state's name, as a heading. */
@Composable
fun LockHeading(state: LockState, title: String = state.label) = LockHeader({ AccountStateDot(state, 48.dp) }, title)

/** What a warning's provider is, as an icon: a tunnel, a cloud, hosting; calls and notifications by what they carry. */
fun warningIcon(w: ThirdPartyWarning): NIcons = when {
    w.about == "media" -> NIcons.Phone
    w.about == "push" -> NIcons.Bell
    w.category.removeSuffix("-decrypting") == "relay" -> NIcons.Tunnel
    w.category.removeSuffix("-decrypting") == "cloud" -> NIcons.Cloud
    w.category == "hosting" -> NIcons.Server
    else -> NIcons.Server
}

/**
 * Red, though allowed: a provider in the path terminates TLS (Cloudflare, ngrok HTTP, a CDN or app host, a proxy the
 * server detected), or this phone's own check found TLS ending before the server ([tlsProblem]). It can read every
 * message. The operator chose it, so Chat connects, and says plainly what it means.
 */
@Composable
fun ReadableInPath(decrypting: List<ThirdPartyWarning>, tlsProblem: String? = null, readMoreOpen: Boolean = false) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        LockHeading(LockState.NotSecure)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            for (w in decrypting) IconLine(warningIcon(w), ThirdPartyWarnings.line(w), tint = Nilaya.colors.danger)
        }
        val providers = decrypting.mapNotNull { it.provider ?: it.listed ?: it.host }.distinct()
        NText(
            if (providers.isNotEmpty()) "${providers.joinToString(" and ")} decrypts the connection to your server, so it can read every message."
            else "Something between this $thisDevice and your server decrypts the connection, so it can read every message.",
        )
        ReadMore(readMoreOpen) {
            IconLine(NIcons.Eye, "That includes your password when you sign in, every file, and who talks to whom. It could also change what passes through.")
            if (providers.isNotEmpty()) {
                IconLine(NIcons.Person, "Your server's operator chose this, so Chat allows it. It isn't secure.")
            }
            if (tlsProblem != null) IconLine(NIcons.LkCompromised, tlsProblem)
            for (w in decrypting) if (w.detected.isNotEmpty()) NMeta("Your server saw ${w.provider ?: "its"} request headers: ${w.detected.joinToString(", ")}.")
            for (why in decrypting.map { it.why }.filter { it.isNotBlank() }.distinct()) NMeta(why)
        }
    }
}

/**
 * Red, for a refused third party (the refusal screen, the lock's sheet). [detail] is the technical reason (the
 * server's message, or "listed as … (…)"), shown only at the end of "Read more".
 */
@Composable
fun UntrustedThirdParty(host: String, detail: String?, readMoreOpen: Boolean = false) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        LockHeading(LockState.NotSecure)
        NText("$host is an untrusted third-party server. Chat can't guarantee your security there, so it won't connect.")
        ReadMore(readMoreOpen) { UntrustedReasons(detail) }
    }
}

@Composable
private fun UntrustedReasons(detail: String?) {
    IconLine(NIcons.LkSecure, "End-to-end encryption only protects you when you control the ends. Here one end is a server you don't control, so encryption can't help.")
    IconLine(NIcons.Eye, "Even if it's only a proxy in between, what passes through it may be read or changed.")
    IconLine(NIcons.Server, "Use a server you run yourself, or ask whoever runs yours.")
    if (!detail.isNullOrBlank()) NMeta(detail)
}

/** The short red note on the sign-in screen for a refused host. */
@Composable
fun UntrustedNote(host: String, detail: String?) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            NIcon(NIcons.LkCompromised, tint = Nilaya.colors.danger, size = 18.dp, description = "Not secure")
            NText("$host is an untrusted third party. Chat won't connect.", color = Nilaya.colors.danger)
        }
        ReadMore { UntrustedReasons(detail) }
    }
}

/** Red, for a connection without encryption (a test-mode server, or the server's `transport.insecure`). */
@Composable
fun NotEncrypted(host: String, detail: String?, readMoreOpen: Boolean = false) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        LockHeading(LockState.NotSecure)
        NText("$host isn't encrypted. Anyone on the network in between can read what's sent.")
        ReadMore(readMoreOpen) {
            IconLine(NIcons.Eye, "Passwords and messages cross the network as plain text, and could be changed on the way.")
            IconLine(NIcons.Server, "Test mode is only for trying things out. Use the server's https address, or ask whoever runs it.")
            if (!detail.isNullOrBlank()) NMeta(detail)
        }
    }
}

/** Amber: who is in the path, one row per provider, and one line about what that means. */
@Composable
fun ThirdPartyInPath(warnings: List<ThirdPartyWarning>, userCa: List<LockParty> = emptyList(), readMoreOpen: Boolean = false) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        LockHeading(LockState.ThirdParty)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            for (w in warnings) IconLine(warningIcon(w), ThirdPartyWarnings.line(w), tint = Nilaya.colors.warning)
            for (p in userCa) IconLine(NIcons.LkMiddleman, "Certificate from a CA installed on this $thisDevice · ${p.host}", tint = Nilaya.colors.warning)
        }
        NText(
            if (warnings.isNotEmpty() && warnings.all { ThirdPartyWarnings.isUnknownVpn(it.provider) }) "This address may be on a company's VPN, which could see who connects and when, not what's said."
            else if (warnings.isNotEmpty()) "Your messages pass through a service you don't control."
            else "Someone besides your server can vouch for its certificate.",
        )
        ReadMore(readMoreOpen) {
            for (provider in warnings.mapNotNull { it.provider ?: it.host }.distinct().filterNot(ThirdPartyWarnings::isUnknownVpn)) {
                IconLine(NIcons.Eye, "$provider keeps the encryption end to end: it can see who connects, when and how much, not what's said.")
            }
            if (warnings.isNotEmpty()) {
                IconLine(NIcons.Person, "Your server's operator chose this. It's allowed, but it's not as private as a server reached directly.")
            }
            if (userCa.isNotEmpty()) {
                IconLine(NIcons.LkMiddleman, "A certificate authority installed on this $thisDevice vouches for the server. Whoever holds it could issue a certificate for any name and read the traffic. That's expected for a household's own CA.")
            }
            for (why in warnings.map { it.why }.filter { it.isNotBlank() }.distinct()) NMeta(why)
        }
    }
}

/** Green: one line. */
@Composable
fun SecureSummary(serverHost: String) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        LockHeading(LockState.Secure)
        NText("Encrypted to $serverHost, which your household runs. Nothing else is in the path.")
    }
}
