package com.amolven.homewren.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.ThirdPartyWarning
import com.amolven.homewren.core.net.ThirdPartyWarnings
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

/**
 * Who else is in the path (spec §5.4, warn tier: a tunnel such as Tailscale or Cloudflare Tunnel, cloud hosting, a
 * proxy in front of the server). The operator's choice and allowed, but the person should know: amber for a provider
 * that keeps TLS end to end, red ("Not secure") for one that decrypts it. [onContinue] shows
 * Cancel / "Sign in anyway" (at sign-in); without it the dialog only explains.
 */
@Composable
fun ThirdPartyWarningDialog(warnings: List<ThirdPartyWarning>, onDismiss: () -> Unit, onContinue: (() -> Unit)? = null) {
    NDialog(onDismiss = onDismiss) { ThirdPartyWarningBody(warnings, onDismiss, onContinue) }
}

/** The dialog's body (also rendered on the computer for review). */
@Composable
fun ThirdPartyWarningBody(warnings: List<ThirdPartyWarning>, onDismiss: () -> Unit, onContinue: (() -> Unit)? = null, readMoreOpen: Boolean = false) {
    Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
        val decrypting = warnings.filter { it.decrypts }
        if (decrypting.isNotEmpty()) ReadableInPath(decrypting, readMoreOpen = readMoreOpen)
        else ThirdPartyInPath(warnings, readMoreOpen = readMoreOpen)
        if (onContinue != null) {
            NButtonRow {
                NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
                NButton("Sign in anyway", onClick = onContinue)
            }
        } else {
            NButtonRow { NButton("OK", onClick = onDismiss) }
        }
    }
}

/**
 * What a warning was acknowledged for: the server and exactly these providers. A provider that turns up later (the
 * media server moved to a cloud host, a proxy put in front) gets its own one-time dialog.
 */
fun warningKey(origin: String, warnings: List<ThirdPartyWarning>): String =
    origin + "|" + warnings.map { "${it.about}:${it.provider ?: it.host}" }.sorted().joinToString(",")

/** Once per server and set of providers: the explanation, after sign-in too (warnings the server reports later). */
@Composable
fun ThirdPartyWarningOnce(chat: ChatHost, origin: String) {
    val version by chat.store.version.collectAsState()
    val warnings = remember(version) { chat.thirdPartyWarnings }
    if (warnings.isEmpty()) return
    val key = warningKey(origin, warnings)
    var seen by remember(key) { mutableStateOf(chat.warningsAcknowledged(key)) }
    if (!seen) ThirdPartyWarningDialog(warnings, onDismiss = { chat.acknowledgeWarnings(key); seen = true })
}

/**
 * A small, persistent line under the chat list's header while a provider is in the path: the amber lock and
 * "Through Tailscale". Tap for the lock's sheet.
 */
@Composable
fun ThirdPartyIndicator(chat: ChatHost) {
    val report = rememberSecurity(chat) ?: return
    val warnings = report.warnings
    if (warnings.isEmpty()) return
    var open by remember { mutableStateOf(false) }
    val red = warnings.any { it.decrypts }
    val providers = warnings.sortedBy { !it.decrypts }.mapNotNull { it.provider ?: it.listed ?: it.host }.distinct()
    val text = (if (red) "Not secure · readable by " else "Through ") + (providers.firstOrNull() ?: "a third party") +
        if (providers.size > 1) " and ${providers.size - 1} more" else ""
    Row(
        modifier = Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = "Who is in the path") { open = true }
            .padding(horizontal = 16.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        val tint = if (red) Nilaya.colors.danger else Nilaya.colors.warning
        NIcon(if (red) NIcons.LkCompromised else NIcons.LkMiddleman, tint = tint, size = 18.dp, description = if (red) "Not secure" else "Third party in the path")
        NMeta(text, color = tint)
    }
    if (open) SecuritySheet(chat, report, onDismiss = { open = false })
}
