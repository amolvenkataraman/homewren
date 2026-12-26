package com.amolven.homewren.ui

import com.amolven.homewren.core.thisDevice
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NIcon
import androidx.compose.ui.unit.sp
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.autofill.ContentType
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.NSkeleton
import com.amolven.nilaya.ui.NAppBar
import com.amolven.homewren.core.api.UntrustedCertificateException
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.core.net.PairingCode
import com.amolven.homewren.core.net.Routes
import com.amolven.homewren.core.net.ServerIdentity
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NNotice
import androidx.compose.ui.text.font.FontFamily
import com.amolven.homewren.core.net.Loopback
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.heading
import androidx.compose.foundation.layout.Row
import com.amolven.homewren.core.api.BlockedHost
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.homewren.core.net.isThirdPartyRefusal
import com.amolven.homewren.core.net.ThirdPartyWarnings
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCard
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Connect to an HFCP server: its address (a bare address means https, never http on its own, §4), username and
 * password; and, when the server's discovery says registration is open, creating an account. The password lives only
 * in memory. After the server signed the phone out, the server and username are filled in and the notice says why.
 */
@Composable
fun SignInScreen(chat: ChatHost, accountFor: String? = null) {
    // [accountFor]: open on the account step for that server (the renders; the app passes nothing).
    var server by rememberSaveable { mutableStateOf(accountFor ?: chat.lastServer) }
    var username by rememberSaveable { mutableStateOf(chat.lastUsername) }
    var displayName by rememberSaveable { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    var register by rememberSaveable { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var disc by remember { mutableStateOf<Discovery?>(null) }
    var discError by remember { mutableStateOf<String?>(null) }
    // A refused third party found by discovery or sign-in (a listed `api`): the host to name and the technical detail.
    var untrusted by remember { mutableStateOf<Pair<String, String>?>(null) }
    // The server uses its own certificate (spec §4.1): who answered, for the person to compare; then the confirmed one.
    var ownCertificate by remember { mutableStateOf(false) }
    var identity by remember { mutableStateOf<ServerIdentity?>(null) }
    var confirmed by remember { mutableStateOf<ServerIdentity?>(null) }
    // Server first (§4.1): the address and what the phone found there; then the account on it.
    var step by rememberSaveable { mutableStateOf(if (accountFor != null || chat.lastServer.isNotBlank() && chat.lastUsername.isNotBlank()) 1 else 0) }
    val scope = rememberCoroutineScope()
    val pairingCode = PairingCode.isOne(server)
    val address = if (pairingCode) null else ServerAddress.parse(server)

    // A pairing code opened from outside the app (a link, the camera app) may come from anyone. The phone contacts
    // nothing before the person says so, and then treats the address like a typed one: a link vouches for no key.
    var offered by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(chat.pairing) {
        chat.pairing?.let { offered = it; step = 0; chat.pairingTaken() }
    }
    LaunchedEffect(pairingCode, server) {
        if (!pairingCode) return@LaunchedEffect
        discError = null
        confirmed = null
        delay(300)
        try {
            val id = chat.pair(server)
            confirmed = id
            server = id.origin.substringAfter("://")
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            discError = if (e is IllegalArgumentException) e.message else e.userMessage("the server")
        }
    }

    // Read the server's discovery document as the address settles: registration, test mode.
    LaunchedEffect(address, confirmed) {
        if (pairingCode) return@LaunchedEffect
        disc = null
        discError = null
        untrusted = null
        ownCertificate = false
        identity = null
        if (confirmed != null && confirmed?.origin != address?.origin) {
            // Another address was typed: what was confirmed isn't about it.
            chat.trust(null)
            confirmed = null
        }
        if (address == null) return@LaunchedEffect
        delay(600)
        try {
            disc = chat.discover(server)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            when {
                e.isThirdPartyRefusal -> untrusted = address.host to e.userMessage(address.host)
                e is UntrustedCertificateException -> { ownCertificate = true; step = 0 } // the code is compared there, also after signing out
                e is IllegalArgumentException -> discError = e.message
                else -> discError = e.userMessage(address.host)
            }
        }
    }
    fun check() {
        val a = address ?: return
        busy = true
        discError = null
        scope.launch {
            try {
                identity = chat.identify(server)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                discError = if (e is IllegalArgumentException) e.message else e.userMessage(a.host)
            } finally {
                busy = false
            }
        }
    }
    val canRegister = disc?.registrationOpen == true
    val registering = register && canRegister
    // Spec §5.4: a server on a third party's host is refused before anything is sent to it.
    val listed = address?.let { ThirdPartyList.app.refusing(it.host) }
    // Warn tier: a tunnel or cloud host in the path. Allowed, after a one-time explanation per server.
    val warnings = address?.let {
        val at = it.origin.substringAfter("://")
        ThirdPartyWarnings.of(it.origin, disc?.api, disc) +
            listOfNotNull(if (Routes.sharedRange(it.host)) ThirdPartyWarnings.via(null, at, unknown = true) else null)
    }.orEmpty()
    var warning by remember { mutableStateOf(false) }
    val ready = address != null && listed == null && untrusted == null && (!address.plainHttp || chat.cleartextAllowed(address.host)) && username.isNotBlank() && password.length >= (if (registering) 8 else 1) && !busy

    fun submit(acknowledged: Boolean = false) {
        if (!ready) return
        if (warnings.isNotEmpty() && !acknowledged && !chat.warningsAcknowledged(warningKey(address.origin, warnings))) {
            warning = true
            return
        }
        if (acknowledged) chat.acknowledgeWarnings(warningKey(address.origin, warnings))
        busy = true
        error = null
        scope.launch {
            try {
                chat.signIn(server, username, password, registering, displayName.takeIf { registering })
                password = ""
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (e.isThirdPartyRefusal) untrusted = address.host to e.userMessage(address.host)
                error = when {
                    e.isThirdPartyRefusal -> null
                    e is IllegalArgumentException -> e.message
                    else -> e.userMessage(address.host)
                }
            } finally {
                busy = false
            }
        }
    }

    identity?.let { id ->
        CompareCodeDialog(
            id.origin.substringAfter("://"), id.fingerprint,
            onMatch = { chat.trust(id); identity = null; confirmed = id },
            onDiffer = {
                chat.trust(null)
                identity = null
                ownCertificate = false
                discError = "Don't sign in here. Something other than your server answers at ${address?.host ?: "this address"}."
            },
            onDismiss = { identity = null },
        )
    }

    if (warning) {
        ThirdPartyWarningDialog(warnings, onDismiss = { warning = false }, onContinue = { warning = false; submit(acknowledged = true) })
    }

    val reachable = address != null && disc != null && listed == null && untrusted == null &&
        (!address.plainHttp || chat.cleartextAllowed(address.host))
    // Spec §5.4's loopback test-mode exception: a test-mode server at localhost (adb reverse) shows as secure.
    val waived = address != null && Loopback.testModeWaived(address.origin, disc)
    val lock = when {
        listed != null || untrusted != null -> LockState.NotSecure
        (disc?.insecure == true || address?.plainHttp == true) && !waived -> LockState.NotSecure
        warnings.any { it.decrypts } -> LockState.NotSecure
        warnings.isNotEmpty() -> LockState.ThirdParty
        else -> LockState.Secure
    }

    Box(modifier = Modifier.fillMaxSize().safeDrawingPadding().imePadding(), contentAlignment = Alignment.TopCenter) {
        if (step == 0) {
            Column(
                modifier = Modifier.widthIn(max = 480.dp).fillMaxSize().verticalScroll(rememberScrollState())
                    .padding(start = 24.dp, end = 24.dp, top = 48.dp, bottom = 16.dp),
                verticalArrangement = Arrangement.spacedBy(24.dp),
            ) {
                Box(
                    modifier = Modifier.size(56.dp).clip(RoundedCornerShape(16.dp)).background(Nilaya.colors.accent),
                    contentAlignment = Alignment.Center,
                ) { NIcon(NIcons.Chat, tint = Nilaya.colors.accentFg, size = 30.dp, stroke = 2f) }
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    NText("Sign in to your household's server", style = Nilaya.type.headlineLarge, modifier = Modifier.semantics { heading() })
                    NText("Your messages stay on it. Nobody else runs it or sees who you talk to.", style = Nilaya.type.bodyLarge, color = Nilaya.colors.muted)
                }
                chat.signedOutNotice?.let { NBanner(it, tone = NTone.Warning) }
                NTextField(
                    server, { server = it; error = null; offered = null }, label = "Server address", keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go,
                    placeholder = "chat.home.example", icon = NIcons.Server,
                    helper = "Whoever runs your household's server can tell you this. A pairing code works too.",
                    onSubmit = { if (reachable && offered == null) step = 1 },
                )
                when {
                    offered != null -> OfferedServerCard(
                        offered.orEmpty().substringAfter("://"),
                        onContinue = { server = offered.orEmpty().substringAfter("://"); offered = null; error = null },
                        onDismiss = { offered = null },
                    )
                    pairingCode -> if (discError != null) NMeta(discError.orEmpty(), color = Nilaya.colors.warning) else NMeta("Checking the server this code is for…")
                    ownCertificate && discError == null -> OwnCertificateCard(address?.host.orEmpty(), busy, onCheck = ::check)
                    else -> ServerCheck(chat, server, address, disc, discError, listed, untrusted, lock, warnings, verified = confirmed != null)
                }
                Spacer(Modifier.weight(1f))
                Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    NButton("Continue", onClick = { step = 1 }, enabled = reachable && offered == null, modifier = Modifier.fillMaxWidth())
                    NText(
                        "Nothing is sent until you sign in.", style = Nilaya.type.meta.copy(textAlign = TextAlign.Center), color = Nilaya.colors.muted,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        } else {
            Column(modifier = Modifier.widthIn(max = 480.dp).fillMaxSize()) {
                NAppBar(if (registering) "Create account" else "", onBack = { step = 0; error = null })
                Column(
                    modifier = Modifier.fillMaxWidth().weight(1f).verticalScroll(rememberScrollState())
                        .padding(start = 24.dp, end = 24.dp, top = if (registering) 4.dp else 8.dp, bottom = 16.dp),
                    verticalArrangement = Arrangement.spacedBy(if (registering) 16.dp else 20.dp),
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        NIcon(NIcons.Server, tint = Nilaya.colors.muted, size = 18.dp)
                        NText(address?.host ?: server, style = Nilaya.type.body, color = Nilaya.colors.muted, maxLines = 1, modifier = Modifier.weight(1f))
                        AccountStatePill(lock)
                    }
                    chat.signedOutNotice?.let { NBanner(it, tone = NTone.Warning) }
                    if (!registering) NText("Sign in", style = Nilaya.type.headlineLarge, modifier = Modifier.semantics { heading() })
                    if (registering) {
                        NTextField(displayName, { displayName = it }, label = "Your name", imeAction = ImeAction.Next, helper = "What people in your chats see.")
                    }
                    NTextField(
                        username, { username = it.trim(); error = null }, label = "Username", imeAction = ImeAction.Next,
                        contentType = if (registering) ContentType.NewUsername else ContentType.Username,
                        icon = if (registering) null else NIcons.Person,
                        helper = if (registering && username.isNotBlank() && address != null) "Your address will be $username@${address.host}" else null,
                    )
                    NTextField(
                        password, { password = it; error = null }, label = "Password",
                        password = true, imeAction = ImeAction.Go, onSubmit = { submit() },
                        contentType = if (registering) ContentType.NewPassword else ContentType.Password,
                        icon = if (registering) null else NIcons.Key,
                        helper = if (registering) "At least 8 characters." else null,
                        error = error,
                    )
                    if (address != null && !reachable) ServerHint(chat, server, address, disc, discError, listed, untrusted)
                    NButton(
                        text = when {
                            busy && registering -> "Creating account…"
                            busy -> "Signing in…"
                            registering -> "Create account"
                            else -> "Sign in"
                        },
                        onClick = { submit() }, enabled = ready, modifier = Modifier.fillMaxWidth(),
                    )
                    if (canRegister) {
                        Box(modifier = Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                            NButton(
                                if (registering) "I already have an account" else "Create account",
                                onClick = { register = !register; error = null }, style = NButtonStyle.Text,
                            )
                        }
                    }
                    Spacer(Modifier.weight(1f))
                    NText(
                        "This $thisDevice will appear in your devices as \u201c${chat.deviceName}\u201d.", style = Nilaya.type.meta.copy(textAlign = TextAlign.Center),
                        color = Nilaya.colors.muted, modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }
    }
}

/**
 * What the phone found at the address (§4.1 `ob-server`): a card with the lock it would show and a line about the
 * server, or what is wrong with the address.
 */
@Composable
private fun ServerCheck(
    chat: ChatHost,
    server: String,
    address: ServerAddress?,
    d: Discovery?,
    discError: String?,
    listed: BlockedHost?,
    untrusted: Pair<String, String>?,
    lock: LockState,
    warnings: List<com.amolven.homewren.core.api.ThirdPartyWarning>,
    verified: Boolean = false,
) {
    if (address == null) {
        if (server.isNotBlank()) ServerHint(chat, server, address, d, discError, listed, untrusted)
        return
    }
    val waived = Loopback.testModeWaived(address.origin, d)
    if (listed != null || untrusted != null || discError != null || d == null || ((d.insecure || address.plainHttp) && !waived)) {
        if (d == null && discError == null && listed == null && untrusted == null && !address.plainHttp) {
            NCard(modifier = Modifier.fillMaxWidth(), padding = 12.dp) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    NSkeleton(Modifier.size(40.dp), circle = true)
                    NText("Checking ${address.host}…", style = Nilaya.type.bodyLarge, color = Nilaya.colors.muted)
                }
            }
        } else {
            ServerHint(chat, server, address, d, discError, listed, untrusted)
        }
        return
    }
    val providers = warnings.mapNotNull { it.provider ?: it.listed ?: it.host }.distinct()
    val title = when (lock) {
        LockState.Secure -> "Secure connection"
        else -> lock.label
    }
    val line = buildString {
        if (verified) append("It has the code you checked. ")
        append(if (providers.isEmpty()) "Reached directly. " else "Reached through ${providers.joinToString(" and ")}. ")
        append("Server runs ${listOfNotNull(d.server?.name ?: "an HFCP server", d.server?.version).joinToString(" ")}.")
    }
    NCard(modifier = Modifier.fillMaxWidth(), padding = 12.dp) {
        Row(modifier = Modifier.padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            AccountStateDot(lock, 40.dp)
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                NText(title, style = Nilaya.type.bodyLargeStrong)
                NText(line, style = Nilaya.type.body, color = Nilaya.colors.muted)
            }
        }
    }
}

/**
 * A pairing link was opened. Anyone can make one that leads to a server of theirs, so the person sees where it goes
 * before the phone contacts anything.
 */
@Composable
fun OfferedServerCard(host: String, onContinue: () -> Unit, onDismiss: () -> Unit) {
    NCard(modifier = Modifier.fillMaxWidth(), padding = 16.dp) {
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            NText("Use the server at $host?", style = Nilaya.type.bodyLargeStrong)
            NText(
                "A pairing link asks for this. Go on only if it came from someone in your household: whoever runs that server gets the password you type.",
                style = Nilaya.type.body, color = Nilaya.colors.muted,
            )
            NButtonRow {
                NButton("Don't use it", onClick = onDismiss, style = NButtonStyle.Text)
                NButton("Use this server", onClick = onContinue)
            }
        }
    }
}

/**
 * A server whose certificate no authority vouches for (spec §4.1). There is no "continue anyway": the person checks who
 * it is, or doesn't sign in.
 */
@Composable
fun OwnCertificateCard(host: String, busy: Boolean, onCheck: () -> Unit) {
    NCard(modifier = Modifier.fillMaxWidth(), padding = 16.dp) {
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            NText("Check that this is your server", style = Nilaya.type.bodyLargeStrong)
            NText(
                "$host uses its own certificate. That's normal for a home server's local address, but someone else's device could answer there too.",
                style = Nilaya.type.body, color = Nilaya.colors.muted,
            )
            NButton(if (busy) "Checking…" else "Show its code", onClick = onCheck, enabled = !busy, style = NButtonStyle.Secondary, modifier = Modifier.fillMaxWidth())
        }
    }
}

/** The server's code to compare with one the person already trusts; only a match goes on. */
@Composable
fun CompareCodeDialog(host: String, fingerprint: String, onMatch: () -> Unit, onDiffer: () -> Unit, onDismiss: () -> Unit) {
    NDialog(onDismiss = onDismiss, title = "Do the codes match?") {
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            NText("The server at $host has this code:", style = Nilaya.type.body)
            ServerCode(fingerprint)
            NText(
                "Compare all of it with the code on a phone or computer that's already signed in (Settings, Works without internet), or in the server's log.",
                style = Nilaya.type.body, color = Nilaya.colors.muted,
            )
        }
        NButtonRow(modifier = Modifier.padding(top = 16.dp)) {
            NButton("They're different", onClick = onDiffer, style = NButtonStyle.Text)
            NButton("They match", onClick = onMatch)
        }
    }
}

/** The fingerprint of the server's key, two lines of four groups, so it can be read out and compared. */
@Composable
fun ServerCode(fingerprint: String, modifier: Modifier = Modifier) {
    val lines = fingerprint.split(":").chunked(4).joinToString("\n") { it.joinToString("  ") }
    NNotice(modifier.fillMaxWidth()) {
        NText(lines, style = Nilaya.type.bodyLargeStrong.copy(fontFamily = FontFamily.Monospace, letterSpacing = 0.5.sp), modifier = Modifier.padding(4.dp))
    }
}

/** Under the server field: what the address is (or what is wrong with it), as it is typed. */
@Composable
private fun ServerHint(
    chat: ChatHost,
    server: String,
    address: ServerAddress?,
    d: Discovery?,
    discError: String?,
    listed: BlockedHost?,
    untrusted: Pair<String, String>?,
) {
    val waived = address != null && Loopback.testModeWaived(address.origin, d)
    when {
        d?.insecure == true && !waived -> NMeta(
            "This server is in test mode: your password and messages would cross the network unencrypted. Use it only for testing.",
            color = Nilaya.colors.danger,
        )
        listed != null -> UntrustedNote(address?.host ?: listed.host, "Listed as ${listed.host} (${listed.category}).")
        untrusted != null -> UntrustedNote(untrusted.first, untrusted.second)
        address != null && address.plainHttp && !chat.cleartextAllowed(address.host) -> NMeta(
            "This build of the app connects only over https. A server in test mode (plain http) needs the debug build.",
            color = Nilaya.colors.danger,
        )
        address != null && address.plainHttp && !waived -> NMeta(
            "Plain http is only for a server started in test mode. Your server's normal address starts with https.",
            color = Nilaya.colors.warning,
        )
        discError != null -> NMeta(discError, color = Nilaya.colors.warning)
        d != null -> NMeta(
            "${d.server?.name ?: "HFCP server"} ${d.server?.version.orEmpty()} at ${address?.host}. " +
                if (d.registrationOpen) "Anyone can create an account here." else "Accounts are made by the server's admin.",
        )
        address != null -> NMeta("This $thisDevice will talk to ${address.host} and nothing else.")
        server.isNotBlank() -> NMeta("That doesn't look like a server address.")
        else -> NMeta("Your household server's address.")
    }
}

