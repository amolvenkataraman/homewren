package com.amolven.hcp.ui

import android.annotation.SuppressLint
import android.content.Intent
import android.net.Uri
import android.os.PowerManager
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.autofill.ContentType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NChevron
import com.amolven.nilaya.ui.NBanner
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.draw.clip
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.clickable
import androidx.compose.foundation.border
import androidx.compose.foundation.background
import com.amolven.hcp.core.api.Device
import com.amolven.hcp.core.api.userMessage
import com.amolven.hcp.core.state.ConnState
import com.amolven.hcp.core.text.Times
import com.amolven.hcp.delivery.Delivery
import com.amolven.hcp.session.Chat
import com.amolven.nilaya.ui.NActionRow
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCard
import com.amolven.nilaya.ui.NChoiceCell
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NFactRow
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonPrimitive
import com.amolven.hcp.core.text.now
import com.amolven.hcp.core.state.Presence
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone

/**
 * You: name, picture, password, this phone's connection and background delivery, your devices, signing out; and, after
 * the app crashed, sending its crash log to someone you choose. [crashPicker] and [searchPeople] are for rendering on
 * the computer: the picker open, and people without a server.
 */
@Composable
fun AccountScreen(
    chat: Chat,
    nav: Nav,
    start: String = "main",
    crashPicker: Boolean = false,
    searchPeople: (suspend (String) -> List<com.amolven.hcp.core.api.User>)? = null,
) {
    val store = chat.store
    val version by store.version.collectAsState()
    val conn by chat.conn.collectAsState()
    val reach by chat.reach.collectAsState()
    val me = remember(version) { store.me }
    val cs = chat.session
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val host = chat.saved?.host ?: "the server"
    val use24 = use24Hour()
    var error by remember { mutableStateOf<String?>(null) }
    var note by remember { mutableStateOf<String?>(null) }
    var name by remember(me?.displayName) { mutableStateOf(me?.displayName.orEmpty()) }
    var devices by remember { mutableStateOf<List<Device>?>(null) }
    var revoking by remember { mutableStateOf<Device?>(null) }
    var passwords by remember { mutableStateOf(false) }
    var confirmSignOut by remember { mutableStateOf(false) }
    var background by remember { mutableStateOf(chat.settings.backgroundDelivery) }
    var busy by remember { mutableStateOf(false) }
    var crashLog by remember { mutableStateOf(com.amolven.hcp.CrashLog.read(context)) }
    var crashDialog by remember { mutableStateOf(crashPicker) }

    fun act(done: String? = null, block: suspend () -> Unit) {
        error = null
        note = null
        busy = true
        scope.launch {
            try {
                block()
                note = done
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = e.userMessage(host)
            } finally {
                busy = false
            }
        }
    }

    suspend fun loadDevices() {
        devices = cs?.api?.devices()
    }
    LaunchedEffect(Unit) { runCatching { loadDevices() } }
    // Your status (§6.12): the WebSocket's snapshot usually has it already; ask once in case it hasn't come yet.
    LaunchedEffect(cs) {
        if (cs != null && store.presence.me == null) {
            try {
                val p = cs.api.myStatus()
                store.setMyPresence(p)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                // An older server: no statuses.
            }
        }
    }
    var statusSheet by remember { mutableStateOf(false) }

    val avatarPicker = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        if (uri != null && cs != null) {
            act("Picture updated.") {
                val file = cs.api.upload(UriUpload(context, uri))
                val user = cs.api.updateMe(avatar = JsonPrimitive(file.id))
                store.updateMe(user)
            }
        }
    }

    // Settings (§4.8 st-account) and its sub-pages, as one screen: back returns to the main page first.
    // [start]: the page it opens on; back from there leaves the screen (the chat list's requests row opens "requests").
    var page by rememberSaveable { mutableStateOf(start) }
    var renaming by remember { mutableStateOf(false) }
    var lockSheet by remember { mutableStateOf(false) }
    // Admin › Bridges opens from Settings or from People's reach; back returns where it came from.
    var bridgesFrom by rememberSaveable { mutableStateOf("reach") }
    androidx.activity.compose.BackHandler(enabled = page != start) { page = if (page == "adminBridges") bridgesFrom else "main" }
    val c = Nilaya.colors
    val report = rememberSecurity(chat)

    Column(modifier = Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
        Column(modifier = Modifier.widthIn(max = 720.dp).fillMaxSize()) {
            NAppBar(
                when (page) {
                    "notifications" -> "Notifications"; "devices" -> "Devices"; "about" -> "About"
                    "local" -> "Works without internet"
                    "who" -> "Who can message me"; "status" -> "Your status"; "requests" -> "Message requests"; "reach" -> "People's reach"; "adminBridges" -> "Bridges on this server"
                    else -> "Settings"
                },
                onBack = { if (page != start) page = if (page == "adminBridges") bridgesFrom else "main" else nav.pop() },
            )
            Column(
                modifier = Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(bottom = 16.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
                note?.let { NText(it, style = Nilaya.type.body, color = c.success, modifier = Modifier.padding(horizontal = 16.dp)) }
                when (page) {
                    "notifications" -> Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        NSectionLabel("Messages with the app closed", Modifier.padding(top = 8.dp))
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                            NChoiceCell("Stay connected", selected = background, modifier = Modifier.weight(1f)) {
                                background = true
                                chat.settings.backgroundDelivery = true
                                Delivery.update(context)
                            }
                            NChoiceCell("Only while open", selected = !background, modifier = Modifier.weight(1f)) {
                                background = false
                                chat.settings.backgroundDelivery = false
                                Delivery.update(context)
                            }
                        }
                        NMeta(
                            if (background) "The app keeps one connection to your server open, shown by a quiet \"Connected\" notification. Nothing goes through Google."
                            else "New messages arrive only while the app is open. No notifications otherwise.",
                        )
                        if (background && !ignoringBatteryOptimizations(context)) {
                            NActionRow(NIcons.Bell, "Let it run in the background", "Exempt the app from battery optimisation so the phone doesn't cut the connection") {
                                requestBatteryExemption(context)
                            }
                        }
                        if (!canUseFullScreenIntent(context)) {
                            NActionRow(NIcons.Phone, "Show calls on the lock screen", "Allow full-screen notifications, so incoming calls fill the screen") {
                                chat.settings.askedFullScreenIntent = true
                                openFullScreenIntentSettings(context)
                            }
                        }
                    }
                    "devices" -> {
                        val list = devices
                        if (list == null) NMeta("Loading…", modifier = Modifier.padding(16.dp))
                        list?.forEach { d ->
                            val seen = Times.parse(d.lastSeen)?.let { Times.listTime(it, now(), TimeZone.currentSystemDefault(), use24 = use24) }
                            NListRow(
                                title = d.name.ifBlank { "Unnamed device" },
                                meta = if (d.current) "This phone" else seen?.let { "Last seen $it" },
                                icon = if (d.current) NIcons.Phone else NIcons.Devices,
                                trailing = if (!d.current) {
                                    { NIconButton(NIcons.Close, "Sign out ${d.name}", onClick = { revoking = d }, tint = c.muted) }
                                } else null,
                            )
                        }
                    }
                    // Reach, contact rules and requests (spec §6.10): ReachSettings.kt.
                    "who" -> WhoCanMessagePage(cs, host)
                    "status" -> StatusSharingPage(cs, host)
                    "requests" -> RequestsPage(chat, host, onOpen = { nav.openChat(it) })
                    "reach" -> PeopleReachPage(cs, host, onBridges = { bridgesFrom = "reach"; page = "adminBridges" })
                    "adminBridges" -> AdminBridgesPage(cs, host)
                    "local" -> LocalAccessPage(chat)
                    "about" -> Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                        NFactRow("App") { NText("Chat ${appVersion(context)}") }
                        NFactRow("Protocol") { NText("HCP v0.1") }
                        NFactRow("Server") { NText(chat.saved?.origin.orEmpty()) }
                        NFactRow("Connection") {
                            NText(
                                when (conn) {
                                    ConnState.Live -> "Connected"
                                    ConnState.Polling -> "Connected (long-polling)"
                                    ConnState.Connecting -> "Connecting…"
                                    ConnState.Offline -> "Offline"
                                },
                            )
                        }
                        NMeta(thirdPartiesLine(com.amolven.hcp.core.net.ThirdPartyList.app))
                    }
                    else -> {
                        // The profile.
                        Column(modifier = Modifier.fillMaxWidth().padding(top = 8.dp, bottom = 16.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                            val mine = remember(version) { store.presence.me }
                            val shows = remember(version) { me?.let { store.presenceOf(it.addr) } }
                            Box {
                                PersonAvatar(
                                    me?.displayName ?: "You", me?.avatarUrl, me?.avatar, size = 96.dp, key = me?.addr ?: "you", presence = shows,
                                    modifier = Modifier.clickable(enabled = mine != null, role = Role.Button, onClickLabel = "Change your status") { statusSheet = true },
                                )
                                Box(
                                    modifier = Modifier.align(Alignment.BottomStart).offset(x = (-6).dp, y = 6.dp).size(40.dp).clip(CircleShape).background(c.bg).padding(3.dp)
                                        .clip(CircleShape).background(c.accent)
                                        .clickable(enabled = !busy, role = Role.Button, onClickLabel = "Change picture") {
                                            avatarPicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                                        },
                                    contentAlignment = Alignment.Center,
                                ) { NIcon(NIcons.Camera, tint = c.accentFg, size = 18.dp, description = "Change picture") }
                            }
                            NText(
                                me?.displayName?.ifBlank { null } ?: me?.addr.orEmpty(), style = Nilaya.type.headline,
                                modifier = Modifier.padding(top = 12.dp).clip(RoundedCornerShape(8.dp))
                                    .clickable(role = Role.Button, onClickLabel = "Change your name") { renaming = true }.padding(horizontal = 6.dp),
                            )
                            NText("${me?.addr.orEmpty()}@$host".replace("@@", "@").let { if ('@' in me?.addr.orEmpty()) me?.addr.orEmpty() else it }, style = Nilaya.type.body, color = c.muted)
                            if (mine != null) {
                                val at = now()
                                val own = Presence.ownStatus(mine, at)
                                StatusLine(
                                    Presence.statusLine(mine, at, TimeZone.currentSystemDefault(), com.amolven.hcp.core.text.systemDateNames(), use24),
                                    own, shows ?: own.shows, onClick = { statusSheet = true }, modifier = Modifier.padding(top = 8.dp),
                                )
                            }
                        }
                        // The connection card: opens the account lock's sheet.
                        if (report != null) {
                            Row(
                                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp).clip(RoundedCornerShape(16.dp)).background(c.surface)
                                    .border(1.dp, c.border, RoundedCornerShape(16.dp))
                                    .clickable(role = Role.Button, onClickLabel = "Show who is in the path") { lockSheet = true }
                                    .padding(horizontal = 16.dp, vertical = 12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(12.dp),
                            ) {
                                AccountStateDot(report.state, 40.dp)
                                Column(modifier = Modifier.weight(1f)) {
                                    NText(if (reach?.local == true) "Connected directly" else "Connected to $host", style = Nilaya.type.bodyLargeStrong, maxLines = 1)
                                    val providers = report.warnings.mapNotNull { it.provider ?: it.host }.distinct()
                                    NText(
                                        report.state.label + " · " + when {
                                            providers.isNotEmpty() -> "through ${providers.joinToString(", ")}"
                                            reach?.local == true -> "straight to ${reach?.at}"
                                            report.tlsBlocked -> "not checked, the TLS check was blocked"
                                            else -> "reached directly"
                                        },
                                        style = Nilaya.type.body, color = c.muted, maxLines = 2,
                                    )
                                }
                                NChevron()
                            }
                        }
                        Spacer(Modifier.height(8.dp))
                        if (store.requests.isNotEmpty()) {
                            NListRow("Message requests", meta = "${store.requests.size} waiting", icon = NIcons.Chat, trailing = { NChevron() }, onClick = { page = "requests" })
                        }
                        NListRow("Notifications", meta = if (background) "Stay connected" else "Only while the app is open", icon = NIcons.Bell, trailing = { NChevron() }, onClick = { page = "notifications" })
                        me?.voicemail?.let { on ->
                            com.amolven.nilaya.ui.NSwitchRow(
                                "Voicemail", checked = on, icon = NIcons.Voicemail, enabled = !busy && cs != null,
                                meta = if (on) "People here can leave a message when you don’t answer" else "People here can’t leave a message when you don’t answer",
                                onChange = { v -> act { store.updateMe(cs!!.api.updateMe(voicemail = v)) } },
                            )
                        }
                        NListRow(
                            "Works without internet",
                            meta = when {
                                chat.saved?.routes.isNullOrEmpty() -> "Not set up on your server"
                                reach?.local == true -> "Connected directly now"
                                else -> "Ready for when you're at home"
                            },
                            icon = NIcons.Home, trailing = { NChevron() }, onClick = { page = "local" },
                        )
                        NListRow("Your status", meta = "Where people see you're online", icon = NIcons.Eye, trailing = { NChevron() }, onClick = { page = "status" })
                        NListRow("Who can message me", meta = "People outside your household", icon = NIcons.Shield, trailing = { NChevron() }, onClick = { page = "who" })
                        NListRow("Bridges", meta = "Chat with people on Matrix, Discord, WhatsApp…", icon = NIcons.NetBridge, trailing = { NChevron() }, onClick = { nav.push(Route.Bridges) })
                        if (me?.admin == true) {
                            NListRow("People's reach", meta = "Who each account can talk to", icon = NIcons.People, trailing = { NChevron() }, onClick = { page = "reach" })
                            NListRow(
                                "Bridges on this server", meta = "Built-in bridges and everyone's bridges", icon = NIcons.Server, trailing = { NChevron() },
                                onClick = { bridgesFrom = "main"; page = "adminBridges" },
                            )
                        }
                        NListRow("Devices", meta = devices?.let { "${it.size} signed in" } ?: "Your phones and computers", icon = NIcons.Devices, trailing = { NChevron() }, onClick = { page = "devices" })
                        NListRow("Password", meta = "Other devices may need to sign in again", icon = NIcons.Key, trailing = { NChevron() }, onClick = { passwords = true })
                        if (me?.avatar != null) {
                            NListRow("Remove picture", icon = NIcons.Photo, onClick = {
                                act("Picture removed.") { cs?.api?.updateMe(avatar = JsonNull)?.let(store::updateMe) }
                            })
                        }
                        NListRow("About", meta = "Chat ${appVersion(context)} · protocol HCP v0.1", icon = NIcons.Info, trailing = { NChevron() }, onClick = { page = "about" })
                        crashLog?.let { log ->
                            val n = com.amolven.hcp.CrashLog.count(log)
                            NListRow(
                                "Send crash log to…", meta = "The app crashed ${if (n == 1) "once" else "$n times"} · stack traces only, no messages",
                                icon = NIcons.Alert, trailing = { NChevron() }, onClick = { crashDialog = true },
                            )
                        }
                        Spacer(Modifier.height(16.dp))
                        NListRow("Sign out", icon = NIcons.Logout, titleColor = c.danger, strong = true, onClick = { confirmSignOut = true })
                    }
                }
            }
        }
    }
    if (lockSheet && report != null) SecuritySheet(chat, report, onDismiss = { lockSheet = false })
    val log = crashLog
    if (crashDialog && log != null) {
        CrashLogDialog(
            crashes = com.amolven.hcp.CrashLog.count(log),
            me = me?.addr,
            search = searchPeople ?: { q -> cs?.api?.users(q).orEmpty() },
            onDismiss = { crashDialog = false },
            onDelete = {
                crashDialog = false
                com.amolven.hcp.CrashLog.clear(context)
                crashLog = null
                note = "Crash log deleted."
            },
            onSend = { person ->
                crashDialog = false
                val who = person.displayName.ifBlank { person.addr }
                act("Crash log sent to $who.") {
                    val session = cs ?: error("Not signed in.")
                    val conv = session.createConversation("direct", listOf(person.addr)) ?: error("Couldn't open a chat with $who.")
                    val job = session.send(conv.id, com.amolven.hcp.CrashLog.message(context, log)) ?: error("Couldn't send the crash log.")
                    // On its way is enough: it's in the outbox and goes when the connection is back.
                    kotlinx.coroutines.withTimeoutOrNull(15_000) { job.join() }
                    val failed = store.entry(conv.id)?.pending?.firstOrNull { it.status == com.amolven.hcp.core.state.Pending.Status.Failed }
                    if (failed != null) error(failed.error ?: "Couldn't send the crash log.")
                    com.amolven.hcp.CrashLog.clear(context)
                    crashLog = null
                }
            },
        )
    }
    if (statusSheet) {
        StatusSheet(
            current = Presence.ownStatus(store.presence.me, now()),
            onDismiss = { statusSheet = false },
            onPick = { status, expiry ->
                statusSheet = false
                act {
                    val until = expiry?.let { Presence.expiryAt(it, now(), TimeZone.currentSystemDefault()) }
                    cs?.setStatus(status, until)
                }
            },
        )
    }
    if (renaming) {
        NDialog(onDismiss = { renaming = false }, title = "Your name") {
            NTextField(name, { name = it }, label = "As others see it", modifier = Modifier.fillMaxWidth())
            NButtonRow(modifier = Modifier.padding(top = 8.dp)) {
                NButton("Cancel", onClick = { renaming = false }, style = NButtonStyle.Text)
                NButton("Save", enabled = !busy && name.isNotBlank() && name.trim() != me?.displayName, onClick = {
                    renaming = false
                    act("Name saved.") { cs?.api?.updateMe(displayName = name.trim())?.let(store::updateMe) }
                })
            }
        }
    }
    revoking?.let { d ->
        NDialog(onDismiss = { revoking = null }, title = "Sign out ${d.name.ifBlank { "this device" }}?") {
            NMeta("It stops getting messages at once and has to sign in again.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { revoking = null }, style = NButtonStyle.Text)
                NButton("Sign out", style = NButtonStyle.Danger, onClick = {
                    revoking = null
                    act("${d.name.ifBlank { "The device" }} was signed out.") {
                        cs?.api?.revokeDevice(d.id)
                        loadDevices()
                    }
                })
            }
        }
    }
    if (passwords) {
        var old by remember { mutableStateOf("") }
        var new by remember { mutableStateOf("") }
        NDialog(onDismiss = { passwords = false }, title = "Change password") {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                NTextField(old, { old = it }, label = "Current password", password = true, contentType = ContentType.Password)
                NTextField(new, { new = it }, label = "New password (at least 8 characters)", password = true, contentType = ContentType.NewPassword)
            }
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { passwords = false }, style = NButtonStyle.Text)
                NButton("Change", enabled = old.isNotEmpty() && new.length >= 8, onClick = {
                    passwords = false
                    val o = old
                    val n = new
                    act("Password changed.") { cs?.api?.changePassword(o, n) }
                })
            }
        }
    }
    if (confirmSignOut) {
        NDialog(onDismiss = { confirmSignOut = false }, title = "Sign out of $host?") {
            NMeta("Messages stay on your server. This phone forgets them and stops getting notifications.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirmSignOut = false }, style = NButtonStyle.Text)
                NButton("Sign out", style = NButtonStyle.Danger, onClick = {
                    confirmSignOut = false
                    chat.signOut()
                })
            }
        }
    }
}

private fun ignoringBatteryOptimizations(context: android.content.Context): Boolean =
    context.getSystemService(PowerManager::class.java)?.isIgnoringBatteryOptimizations(context.packageName) == true

/** The system's own "allow background activity" prompt; on refusal, its settings list. */
@SuppressLint("BatteryLife") // a messaging app whose only delivery is its own connection: the documented use case
private fun requestBatteryExemption(context: android.content.Context) {
    val direct = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:${context.packageName}"))
    runCatching { context.startActivity(direct) }.onFailure {
        runCatching { context.startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)) }
    }
}

private fun appVersion(context: android.content.Context): String =
    runCatching { context.packageManager.getPackageInfo(context.packageName, 0).versionName }.getOrNull().orEmpty()

/** Settings, Works without internet (spec §4.1): how the phone reaches the server at home, and pairing another device. */
@Composable
private fun LocalAccessPage(chat: Chat) {
    val c = Nilaya.colors
    val reach by chat.reach.collectAsState()
    val saved = chat.saved ?: return
    val pin = saved.tlsPin
    val clipboard = androidx.compose.ui.platform.LocalClipboardManager.current
    Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        if (saved.routes.isEmpty()) {
            NText(
                "Your server doesn't offer a local address, so this phone needs the internet to reach it, even at home. " +
                    "Whoever runs the server can turn that on; the phone then picks it up by itself.",
                style = Nilaya.type.body, color = c.muted,
            )
        } else {
            NText(
                "On your home Wi-Fi or your own VPN this phone talks straight to your server, so chats and calls inside your household go on when the internet is down. " +
                    "It switches by itself. People on other servers have to wait until the internet is back.",
                style = Nilaya.type.body, color = c.muted,
            )
            NSectionLabel("Connected through", Modifier.padding(top = 4.dp))
            NCard(modifier = Modifier.fillMaxWidth(), padding = 4.dp) {
                saved.routes.forEach { r ->
                    NListRow(
                        r.shown, meta = if (r.pinned) "Direct, with the server's own certificate" else "Direct, with the normal certificate",
                        icon = NIcons.Home, trailing = if (reach?.local == true && reach?.at == r.shown) ({ NTag("In use") }) else null,
                    )
                }
                if (saved.routes.none { it.pinned && it.url == saved.origin }) {
                    NListRow(saved.host, meta = "By its name", icon = NIcons.Globe, trailing = if (reach?.local == false) ({ NTag("In use") }) else null)
                }
            }
            val vpnBlocks by chat.vpnBlocks.collectAsState()
            if (reach == null) NMeta(if (vpnBlocks) VPN_BLOCKS else "No address answers right now. The phone keeps looking.", color = c.warning)
        }
        val code = pin?.let { com.amolven.hcp.session.Ed25519.fingerprint(it.key) }
        if (pin != null && code != null) {
            NSectionLabel("Your server's code", Modifier.padding(top = 4.dp))
            ServerCode(code)
            NMeta("It's the same at every address. A device that signs in at home asks you to compare it.")
            saved.routes.firstOrNull { it.pinned }?.let { r ->
                NButton(
                    "Copy a pairing code", icon = NIcons.Copy, style = NButtonStyle.Secondary,
                    onClick = {
                        clipboard.setText(androidx.compose.ui.text.AnnotatedString(com.amolven.hcp.core.net.PairingCode(r.url, pin.key).encode()))
                        com.amolven.nilaya.ui.NNotices.show("Copied. Paste it as the server address on the other phone.")
                    },
                )
                NMeta("For signing in on another phone at home without comparing. It isn't a password: it only says which server is yours.")
            }
        }
    }
}
