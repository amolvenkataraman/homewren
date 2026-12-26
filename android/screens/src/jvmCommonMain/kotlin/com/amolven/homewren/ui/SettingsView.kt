// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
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
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.autofill.ContentType
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Children
import com.amolven.homewren.core.api.Device
import com.amolven.homewren.core.api.Upload
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.state.Presence
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.core.text.now
import com.amolven.homewren.core.thisDevice
import com.amolven.homewren.session.ChatBase
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCard
import com.amolven.nilaya.ui.NChevron
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NFactRow
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonPrimitive

/** What Settings needs from the device it runs on: its own pages and rows, and its picture picker. */
interface SettingsDevice {
    val version: String

    /** The device's own pages by id, with their titles; "notifications" is always there. */
    val pages: Map<String, String> get() = emptyMap()

    /** One line about the "notifications" page, for its row. */
    val notificationsMeta: String

    /** The page [id]: "notifications" or one of [pages]. */
    @Composable fun Page(id: String)

    /** Rows for [pages], under Devices; [open] shows one. */
    @Composable fun Rows(open: (String) -> Unit) {}

    /** Rows at the end, above Sign out. [act] runs something against the server, showing its failure or the note. */
    @Composable fun LastRows(act: (String?, suspend () -> Unit) -> Unit) {}

    /** Lets the person choose their picture. */
    @Composable fun picturePicker(onPicked: (Upload) -> Unit): () -> Unit
}

/**
 * Settings (§4.8): you (name, picture, status, password), your devices, who can reach you, the bridges, signing out,
 * and the device's own pages and rows ([SettingsDevice]). [start]: the page it opens on; back from there leaves the
 * screen (the chat list's requests row opens "requests").
 */
@Composable
fun SettingsView(
    chat: ChatBase,
    device: SettingsDevice,
    nav: Nav,
    start: String = "main",
) {
    val store = chat.store
    val version by store.version.collectAsState()
    val conn by chat.conn.collectAsState()
    val reach by chat.reach.collectAsState()
    val me = remember(version) { store.me }
    val cs = chat.session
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
    var busy by remember { mutableStateOf(false) }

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

    val pickPicture = device.picturePicker { picked ->
        if (cs != null) {
            act("Picture updated.") {
                val file = cs.api.upload(picked)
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
    // Admin › Accounts: the account that is open on it.
    var account by rememberSaveable { mutableStateOf<String?>(null) }
    fun back() {
        when {
            page == "reach" && account != null -> account = null
            page != start -> page = if (page == "adminBridges") bridgesFrom else "main"
            else -> nav.pop()
        }
    }
    com.amolven.nilaya.ui.PlatformBackHandler(enabled = page != start || account != null, onBack = ::back)
    val children = remember(version) { store.children }
    val approvals = remember(version) { store.approvals }
    val myChild = remember(version) { store.myChild }
    val childActions = rememberChildActions(cs, host)
    val c = Nilaya.colors
    val report = rememberSecurity(chat)

    Column(modifier = Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
        Column(modifier = Modifier.widthIn(max = 720.dp).fillMaxSize()) {
            NAppBar(
                when (page) {
                    "notifications" -> "Notifications"; "devices" -> "Devices"; "about" -> "About"
                    "local" -> "Works without internet"
                    "who" -> "Who can message me"; "status" -> "Your status"; "requests" -> "Message requests"; "reach" -> account?.let { if (it == NEW_ACCOUNTS) "New accounts start with" else store.personName(it) } ?: "Accounts"
                    "approvals" -> "Approvals"; "children" -> "Children"; "rules" -> "Your rules"; "adminBridges" -> "Bridges on this server"
                    else -> device.pages[page] ?: "Settings"
                },
                onBack = ::back,
            )
            Column(
                modifier = Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(bottom = 16.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
                note?.let { NText(it, style = Nilaya.type.body, color = c.success, modifier = Modifier.padding(horizontal = 16.dp)) }
                when (page) {
                    "notifications", in device.pages -> device.Page(page)
                    "devices" -> {
                        val list = devices
                        if (list == null) NMeta("Loading…", modifier = Modifier.padding(16.dp))
                        list?.forEach { d ->
                            val seen = Times.parse(d.lastSeen)?.let { Times.listTime(it, now(), TimeZone.currentSystemDefault(), use24 = use24) }
                            NListRow(
                                title = d.name.ifBlank { "Unnamed device" },
                                meta = if (d.current) "This $thisDevice" else seen?.let { "Last seen $it" },
                                icon = if (d.current && thisDevice == "phone") NIcons.Phone else NIcons.Devices,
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
                    // Children's accounts (§6.13): ChildrenScreens.kt.
                    "approvals" -> ApprovalsPage(approvals, childActions)
                    "children" -> ChildrenPage(children, approvals, childActions, find = { cs?.api?.users(it).orEmpty() })
                    "rules" -> {
                        // Read here, the news about a trusted adult has been seen.
                        LaunchedEffect(myChild?.trustRemoved) { myChild?.trustRemoved?.let { chat.acknowledgeWarnings(trustRemovedKey(it)) } }
                        if (myChild != null) MyRulesPage(myChild, childActions) else NMeta("Your account has no rules any more.", modifier = Modifier.padding(16.dp))
                    }
                    "reach" -> AccountsPage(cs, host, account, onOpen = { account = it }, onBridges = { bridgesFrom = "reach"; page = "adminBridges" })
                    "adminBridges" -> AdminBridgesPage(cs, host)
                    "local" -> LocalAccessPage(chat)
                    "about" -> Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                        NFactRow("App") { NText("Chat ${device.version}") }
                        NFactRow("Protocol") { NText("HFCP v0.1") }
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
                        NMeta(thirdPartiesLine(com.amolven.homewren.core.net.ThirdPartyList.app))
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
                                            pickPicture()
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
                                    Presence.statusLine(mine, at, TimeZone.currentSystemDefault(), com.amolven.homewren.core.text.systemDateNames(), use24),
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
                        if (myChild != null) NListRow(
                            "Your rules", meta = "Set by ${Children.guardians(myChild, "and")}", icon = NIcons.Shield, trailing = { NChevron() }, onClick = { page = "rules" },
                        )
                        if (approvals.isNotEmpty()) NListRow("Approvals", meta = "${approvals.size} waiting for your yes", icon = NIcons.PersonAdd, trailing = { NChevron() }, onClick = { page = "approvals" })
                        if (children.isNotEmpty()) NListRow(
                            "Children", meta = Children.list(children.map { it.name }, "and"), icon = NIcons.People, trailing = { NChevron() }, onClick = { page = "children" },
                        )
                        NListRow("Notifications", meta = device.notificationsMeta, icon = NIcons.Bell, trailing = { NChevron() }, onClick = { page = "notifications" })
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
                            NListRow("Accounts", meta = "Who each can talk to and what it may do", icon = NIcons.People, trailing = { NChevron() }, onClick = { page = "reach" })
                            NListRow(
                                "Bridges on this server", meta = "Built-in bridges and everyone's bridges", icon = NIcons.Server, trailing = { NChevron() },
                                onClick = { bridgesFrom = "main"; page = "adminBridges" },
                            )
                        }
                        NListRow("Devices", meta = devices?.let { "${it.size} signed in" } ?: "Your phones and computers", icon = NIcons.Devices, trailing = { NChevron() }, onClick = { page = "devices" })
                        device.Rows(open = { page = it })
                        NListRow("Password", meta = "Other devices may need to sign in again", icon = NIcons.Key, trailing = { NChevron() }, onClick = { passwords = true })
                        if (me?.avatar != null) {
                            NListRow("Remove picture", icon = NIcons.Photo, onClick = {
                                act("Picture removed.") { cs?.api?.updateMe(avatar = JsonNull)?.let(store::updateMe) }
                            })
                        }
                        NListRow("About", meta = "Chat ${device.version} · protocol HFCP v0.1", icon = NIcons.Info, trailing = { NChevron() }, onClick = { page = "about" })
                        device.LastRows(::act)
                        Spacer(Modifier.height(16.dp))
                        NListRow("Sign out", icon = NIcons.Logout, titleColor = c.danger, strong = true, onClick = { confirmSignOut = true })
                    }
                }
            }
        }
    }
    if (lockSheet && report != null) SecuritySheet(chat, report, onDismiss = { lockSheet = false })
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
            NMeta("Messages stay on your server. This $thisDevice forgets them and stops getting notifications.")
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

/** Settings, Works without internet (spec §4.1): how the device reaches the server at home, and pairing another device. */
@Composable
private fun LocalAccessPage(chat: ChatBase) {
    val c = Nilaya.colors
    val reach by chat.reach.collectAsState()
    val saved = chat.saved ?: return
    val pin = saved.tlsPin
    val clipboard = androidx.compose.ui.platform.LocalClipboardManager.current
    Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        if (saved.routes.isEmpty()) {
            NText(
                "Your server doesn't offer a local address, so this $thisDevice needs the internet to reach it, even at home. " +
                    "Whoever runs the server can turn that on; the $thisDevice then picks it up by itself.",
                style = Nilaya.type.body, color = c.muted,
            )
        } else {
            NText(
                "On your home Wi-Fi or your own VPN this $thisDevice talks straight to your server, so chats and calls inside your household go on when the internet is down. " +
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
            if (reach == null) NMeta(if (vpnBlocks) VPN_BLOCKS else "No address answers right now. The $thisDevice keeps looking.", color = c.warning)
        }
        val code = pin?.let { com.amolven.homewren.session.Ed25519.fingerprint(it.key) }
        if (pin != null && code != null) {
            NSectionLabel("Your server's code", Modifier.padding(top = 4.dp))
            ServerCode(code)
            NMeta("It's the same at every address. A device that signs in at home asks you to compare it.")
            saved.routes.firstOrNull { it.pinned }?.let { r ->
                NButton(
                    "Copy a pairing code", icon = NIcons.Copy, style = NButtonStyle.Secondary,
                    onClick = {
                        clipboard.setText(androidx.compose.ui.text.AnnotatedString(com.amolven.homewren.core.net.PairingCode(r.url, pin.key).encode()))
                        com.amolven.nilaya.ui.NNotices.show("Copied. Paste it as the server address on the other phone.")
                    },
                )
                NMeta("For signing in on another phone at home without comparing. It isn't a password: it only says which server is yours.")
            }
        }
    }
}
