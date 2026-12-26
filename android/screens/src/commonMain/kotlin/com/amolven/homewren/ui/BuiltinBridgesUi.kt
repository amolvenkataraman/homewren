package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.autofill.ContentType
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Bridge
import com.amolven.homewren.core.api.Builtin
import com.amolven.homewren.core.api.BuiltinOffer
import com.amolven.homewren.core.api.BuiltinTone
import com.amolven.homewren.core.api.Networks
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NFactRow
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya

/*
 * Settings › Bridges' built-in bridges (spec §10.10): a network the server bridges itself (Matrix), set up here and
 * never in chat. The person types their Matrix ID and password once; the password goes in one request and is kept
 * nowhere, here included (the field is emptied as soon as it is sent). No token is shown or reissued, and the hosts
 * it reaches are the server's to decide. The words and states are core's (Builtin.kt).
 */

/** What the card says after an action: an error, or a warning from a login that worked (an unverified device). */
data class BuiltinNotice(val error: String? = null, val warning: String? = null, val info: String? = null)

/**
 * One built-in network: unavailable (the server's `why`), the form to connect, or my bridge with its state and
 * actions. [formOpen] shows the login form for an existing bridge (Log in, Log in again).
 */
@Composable
fun BuiltinBridgeCard(
    offer: BuiltinOffer,
    busy: Boolean,
    notice: BuiltinNotice?,
    formOpen: Boolean,
    onOpenForm: (Boolean) -> Unit,
    onConnect: (account: String, homeserver: String, password: String, recovery: String) -> Unit,
    onLogin: (password: String, homeserver: String, recovery: String) -> Unit,
    onLogout: () -> Unit,
    onDelete: () -> Unit,
    modifier: Modifier = Modifier,
    onResume: () -> Unit = {},
) {
    val c = Nilaya.colors
    val label = offer.name.ifBlank { Networks.label(offer.net) }
    val b = offer.bridge
    var confirm by remember { mutableStateOf<String?>(null) }
    val shape = RoundedCornerShape(16.dp)
    Column(
        modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp).clip(shape).background(c.surface).border(1.dp, c.border, shape)
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            Box(Modifier.size(44.dp).clip(CircleShape).background(c.surface2), contentAlignment = Alignment.Center) {
                NIcon(networkIcon(offer.net) ?: NIcons.NetOther, tint = c.fg, size = 24.dp)
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                NText(Builtin.title(offer), style = Nilaya.type.bodyLargeStrong, maxLines = 2)
                NText(
                    if (b != null) "${offer.net}/… in New chat" else "Run by this server: nothing to install",
                    style = Nilaya.type.meta.copy(fontFamily = if (b != null) FontFamily.Monospace else null), color = c.muted, maxLines = 1,
                )
            }
            if (b != null) StateTag(b)
        }
        when {
            !offer.available && b == null -> {
                if (offer.about.isNotBlank()) NMeta(offer.about)
                NBanner(
                    com.amolven.homewren.core.api.Bridges.sentence(offer.why).ifEmpty { "An admin hasn’t turned $label on for you." },
                    tone = NTone.Info, icon = NIcons.Block,
                )
            }
            b == null -> {
                if (offer.about.isNotBlank()) NMeta(offer.about)
                notice?.let { Notices(it) }
                BuiltinLoginForm(
                    label = label, askAccount = true, busy = busy, submit = if (busy) "Connecting…" else "Connect",
                    onSubmit = { account, homeserver, password, recovery -> onConnect(account, homeserver, password, recovery) },
                )
            }
            else -> {
                BridgeFacts(b, label)
                if (!offer.available) offer.why?.let { NMeta(com.amolven.homewren.core.api.Bridges.sentence(it)) }
                notice?.let { Notices(it) }
                if (formOpen) {
                    BuiltinLoginForm(
                        label = label, askAccount = false, busy = busy, submit = if (busy) "Logging in…" else "Log in",
                        onCancel = { onOpenForm(false) },
                        onSubmit = { _, homeserver, password, recovery -> onLogin(password, homeserver, recovery) },
                    )
                } else {
                    // The main action last (at the end, or on top when they stack).
                    NButtonRow {
                        NButton("Delete", onClick = { confirm = "delete" }, style = NButtonStyle.DangerOutlined, icon = NIcons.Trash, compact = true, enabled = !busy)
                        if (Builtin.loggedIn(b)) NButton("Log out", onClick = { confirm = "logout" }, style = NButtonStyle.Text, icon = NIcons.Logout, compact = true, enabled = !busy)
                        if (b.disabled) NButton("Resume", onClick = onResume, style = NButtonStyle.Secondary, icon = NIcons.Refresh, compact = true, enabled = !busy)
                        val canLogin = !b.needsApproval && !b.disabled && Builtin.state(b) !in setOf("off", "paused")
                        if (canLogin) {
                            NButton(
                                if (Builtin.needsLogin(b)) "Log in" else "Log in again", onClick = { onOpenForm(true) },
                                style = if (Builtin.needsLogin(b)) NButtonStyle.Primary else NButtonStyle.Secondary, icon = NIcons.Key, compact = true, enabled = !busy,
                            )
                        }
                    }
                }
            }
        }
    }

    when (confirm) {
        "logout" -> NDialog(onDismiss = { confirm = null }, title = "Log out of $label?") {
            NMeta("The bridge’s device signs out of $label and its keys are forgotten. Your chats stay; log in again to pick up from here.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirm = null }, style = NButtonStyle.Text)
                NButton("Log out", onClick = { confirm = null; onLogout() }, style = NButtonStyle.Danger)
            }
        }
        "delete" -> NDialog(onDismiss = { confirm = null }, title = "Delete your $label bridge?") {
            NMeta(
                "It signs out of $label and the server forgets everything it kept. People from $label leave your chats with them; " +
                    "messages already sent stay. You can connect again later.",
            )
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirm = null }, style = NButtonStyle.Text)
                NButton("Delete", onClick = { confirm = null; onDelete() }, style = NButtonStyle.Danger)
            }
        }
    }
}

/** The state at a glance: its own icon per tone, so colour is never the only signal. */
@Composable
private fun StateTag(b: Bridge) {
    val c = Nilaya.colors
    val (icon, tint) = toneIcon(Builtin.tone(b))
    Row(
        modifier = Modifier.clip(RoundedCornerShape(50)).background(c.surface2).padding(start = 8.dp, end = 10.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        NIcon(icon, tint = tint, size = 16.dp)
        NText(Builtin.stateLabel(b), style = Nilaya.type.meta, color = c.fg, maxLines = 1)
    }
}

@Composable
private fun toneIcon(t: BuiltinTone): Pair<NIcons, androidx.compose.ui.graphics.Color> {
    val c = Nilaya.colors
    return when (t) {
        BuiltinTone.Good -> NIcons.CheckCircle to c.success
        BuiltinTone.Busy -> NIcons.Refresh to c.muted
        BuiltinTone.Attention -> NIcons.Alert to c.warning
        BuiltinTone.Bad -> NIcons.Block to c.danger
    }
}

/** My bridge: account, state in a sentence, whether its device is verified, and the approval it waits for. */
@Composable
private fun BridgeFacts(b: Bridge, label: String) {
    val c = Nilaya.colors
    val info = b.builtin
    Column(
        modifier = Modifier.semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite },
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        NFactRow("Account") { NText(info?.account.orEmpty().ifEmpty { "—" }, style = Nilaya.type.body.copy(fontFamily = FontFamily.Monospace), maxLines = 2) }
        NFactRow("Status") { NText(Builtin.stateLine(b, label), style = Nilaya.type.body) }
        if (Builtin.loggedIn(b) && info != null) {
            NFactRow("Device") {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (info.verified) {
                        NIcon(NIcons.Shield, tint = c.success, size = 16.dp)
                        NText("Verified", style = Nilaya.type.body)
                    } else {
                        NIcon(NIcons.Alert, tint = c.warning, size = 16.dp)
                        NText("Not verified", style = Nilaya.type.body)
                    }
                }
                if (!info.verified) NMeta("Log in again with your recovery key, or verify it from another $label app.")
            }
        }
    }
    if (b.needsApproval) NBanner(Builtin.approvalLine(b), tone = NTone.Warning)
}

@Composable
private fun Notices(n: BuiltinNotice) {
    n.error?.let { NBanner(it, tone = NTone.Danger) }
    n.warning?.let { NBanner(it, tone = NTone.Warning) }
    n.info?.let { NBanner(it, tone = NTone.Info) }
}

/**
 * Matrix ID ([askAccount]), the homeserver under "Advanced", password and an optional recovery key or passphrase.
 * The password and key are emptied here the moment they are handed to [onSubmit].
 */
@Composable
fun BuiltinLoginForm(
    label: String,
    askAccount: Boolean,
    busy: Boolean,
    submit: String,
    onSubmit: (account: String, homeserver: String, password: String, recovery: String) -> Unit,
    onCancel: (() -> Unit)? = null,
    initialAdvanced: Boolean = false,
) {
    val c = Nilaya.colors
    var account by remember { mutableStateOf("") }
    var homeserver by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    var recovery by remember { mutableStateOf("") }
    var advanced by remember { mutableStateOf(initialAdvanced) }
    var touched by remember { mutableStateOf(false) }

    val id = Builtin.matrixAccount(account)
    val accountError = if (askAccount && touched && account.isNotBlank() && id == null) "A Matrix ID looks like @alice:example.org." else null
    val homeError = Builtin.homeserverError(homeserver)
    val ready = !busy && password.isNotEmpty() && homeError == null && (!askAccount || id != null)

    fun send() {
        if (!ready) return
        val p = password
        val r = recovery
        password = ""
        recovery = ""
        onSubmit(id.orEmpty(), homeserver.trim(), p, r)
    }

    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        if (askAccount) {
            NTextField(
                account, { account = it; touched = true }, label = "$label ID", placeholder = "@alice:example.org",
                keyboardType = KeyboardType.Email, imeAction = ImeAction.Next, contentType = ContentType.Username,
                error = accountError, enabled = !busy,
            )
        }
        NTextField(
            password, { password = it }, label = "Password", password = true, imeAction = ImeAction.Next,
            contentType = ContentType.Password, enabled = !busy,
        )
        NTextField(
            recovery, { recovery = it }, label = "Recovery key or passphrase (optional)", password = true, imeAction = ImeAction.Go, onSubmit = ::send,
            helper = "Verifies the bridge with your other $label devices, so it can read your encrypted chats’ history.", enabled = !busy,
        )
        Row(
            modifier = Modifier.clip(RoundedCornerShape(8.dp)).clickable(role = Role.Button, onClickLabel = if (advanced) "Hide advanced" else "Show advanced") { advanced = !advanced }
                .padding(vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            NText("Advanced", style = Nilaya.type.bodyStrong, color = c.accent)
            NIcon(if (advanced) NIcons.ChevUp else NIcons.ChevDown, tint = c.accent, size = 18.dp)
        }
        if (advanced) {
            NTextField(
                homeserver, { homeserver = it }, label = "Homeserver URL", placeholder = "https://matrix.example.org",
                keyboardType = KeyboardType.Uri, error = homeError, enabled = !busy,
                helper = "Only if your server isn’t found from your $label ID.",
            )
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            NIcon(NIcons.Key, tint = c.muted, size = 16.dp)
            NMeta(Builtin.PASSWORD_NOTE)
        }
        NButtonRow {
            if (onCancel != null) NButton("Cancel", onClick = onCancel, style = NButtonStyle.Text, enabled = !busy)
            NButton(submit, onClick = ::send, enabled = ready)
        }
    }
}
