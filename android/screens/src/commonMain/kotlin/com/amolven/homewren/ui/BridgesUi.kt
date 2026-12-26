package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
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
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Bridge
import com.amolven.homewren.core.api.BridgeHint
import com.amolven.homewren.core.api.BridgeRow
import com.amolven.homewren.core.api.BridgeStatus
import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.Builtin
import com.amolven.homewren.core.api.BuiltinAnswer
import com.amolven.homewren.core.api.BuiltinInfo
import com.amolven.homewren.core.api.BuiltinOffer
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.LookupBridge
import com.amolven.homewren.core.api.LookupOption
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.NewBridge
import com.amolven.homewren.core.api.ReachedHost
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.homewren.core.sync.ChatSession
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NChevron
import com.amolven.nilaya.ui.NChoiceCell
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NFactRow
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NSkeleton
import com.amolven.nilaya.ui.NSwitchRow
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/*
 * One bridge per person (spec §10.1, §10.5; web: lib/bridges.ts, components/Bridges.tsx):
 *   - in New chat, `net/…` asks the person's own bridge for that network; the hints show which networks they have;
 *   - Settings › Bridges lists their bridges, adds one (the token shown once, with the command that runs it), and
 *     issues a new token, pauses and deletes.
 * What a bridge is, its lock and its errors are decided in core (Bridges.kt); this file only draws them.
 */

/** What the bridge screens need from the server; [PreviewBridges] fakes it for renders. */
interface BridgeAccess {
    /** The API base, for the command that runs a bridge. */
    val apiBase: String
    suspend fun bridges(): List<Bridge>
    /** `GET /lookup?addr=net/…`: the one option, through my bridge for that network. */
    suspend fun lookup(target: String): LookupOption
    /** `POST /conversations {target}`: the chat's id once the bridge opened it. */
    suspend fun open(target: String): String
    suspend fun create(net: String, name: String, federated: Boolean, reaches: List<String>): NewBridge
    suspend fun setPaused(id: String, paused: Boolean): Bridge
    suspend fun newToken(id: String): NewBridge
    suspend fun delete(id: String)

    // Calls through a bridge (§10.11).
    /** `GET /me/bridges/{id}/usage`. */
    suspend fun usage(id: String): List<com.amolven.homewren.core.api.LineUse> = emptyList()
    /** `GET /me/lines/usage`: mine, on other people's lines. */
    suspend fun myUsage(): List<com.amolven.homewren.core.api.LineUse> = emptyList()
    /** The owner stops someone calling from their line. */
    suspend fun removeFromLine(id: String, line: String, addr: String) {}

    // Built-in bridges (§10.10). An older server has none.
    /** `GET /me/bridges/builtin`. */
    suspend fun builtins(): List<BuiltinOffer> = emptyList()
    /** `POST /me/bridges {builtin, account, homeserver?}`: my bridge, logged out (or waiting for approval). */
    suspend fun createBuiltin(net: String, account: String, homeserver: String?): Bridge = throw UnsupportedOperationException("No built-in bridges here.")
    /** `POST /me/bridges/{id}/login`: the password goes in this one request. */
    suspend fun login(id: String, password: String, homeserver: String?, recovery: String?): BuiltinAnswer = throw UnsupportedOperationException("No built-in bridges here.")
    /** `POST /me/bridges/{id}/logout`. */
    suspend fun logout(id: String): Bridge = throw UnsupportedOperationException("No built-in bridges here.")
}

/** [BridgeAccess] on the signed-in server; [session] is null when signed out. */
class ServerBridges(private val session: () -> ChatSession?) : BridgeAccess {
    private fun s() = session() ?: throw IllegalStateException("You're signed out.")
    override val apiBase: String get() = session()?.api?.base.orEmpty()
    override suspend fun bridges() = s().api.myBridges()
    override suspend fun lookup(target: String): LookupOption {
        val r = s().api.lookup(target)
        return r.options.firstOrNull() ?: LookupOption(network = Bridges.parseBridged(target)?.net.orEmpty(), addr = target, available = false, code = "bridge.none")
    }
    override suspend fun open(target: String): String = s().openBridged(target)?.id ?: throw IllegalStateException("The chat didn't open.")
    override suspend fun create(net: String, name: String, federated: Boolean, reaches: List<String>) = s().api.createBridge(net, name, federated, reaches)
    override suspend fun setPaused(id: String, paused: Boolean) = s().api.updateBridge(id, disabled = paused)
    override suspend fun newToken(id: String) = s().api.rotateBridgeToken(id)
    override suspend fun delete(id: String) = s().api.deleteBridge(id)
    override suspend fun usage(id: String) = s().api.bridgeUsage(id)
    override suspend fun myUsage() = s().api.myUsage()
    override suspend fun removeFromLine(id: String, line: String, addr: String) = s().api.removeFromLine(id, line, addr, admin = false)
    override suspend fun builtins(): List<BuiltinOffer> = try {
        s().api.builtinBridges()
    } catch (e: HfcpException) {
        // A server without built-in bridges (older, or none built in) has no such endpoint.
        if (e.status == 404 || e.status == 405) emptyList() else throw e
    }
    override suspend fun createBuiltin(net: String, account: String, homeserver: String?) = s().api.createBuiltinBridge(net, account, homeserver).bridge
    override suspend fun login(id: String, password: String, homeserver: String?, recovery: String?) = s().api.loginBridge(id, password, homeserver, recovery)
    override suspend fun logout(id: String) = s().api.logoutBridge(id).bridge
}

/**
 * A person's own hosts as the server will classify them (§5.4), from the app's list: refused hosts need an admin,
 * and set the lock. `platforms-e2ee` keeps its amber here; [Bridges.level] makes it red on a federated network.
 */
fun classifyHosts(hosts: List<String>, list: ThirdPartyList = ThirdPartyList.app): List<ReachedHost> = hosts.map { h ->
    val e = list.match(h.removePrefix("*."))
    when {
        e == null -> ReachedHost(h)
        e.refuse -> ReachedHost(h, e.category, "refuse", if (e.category == "platforms-e2ee") "middleman" else "compromised")
        else -> ReachedHost(h, e.category, "warn", list.level(e.category))
    }
}

// ------------------------------------------------------------------------------------------------ New chat

/** The state of `net/…` in New chat: looking it up, its row, asking the bridge, or the bridge's answer. */
sealed interface BridgedState {
    data object Looking : BridgedState
    data class Found(val row: BridgeRow) : BridgedState
    data class Asking(val row: BridgeRow) : BridgedState
    data class Failed(val row: BridgeRow, val error: com.amolven.homewren.core.api.OpenError) : BridgedState
    data class LookupFailed(val message: String) : BridgedState
}

/**
 * Hints for the person's own networks under the New chat field (tapping one types `net/`), or, with no bridge at
 * all, the way to Settings › Bridges.
 */
@Composable
fun BridgeHints(hints: List<BridgeHint>, none: Boolean, onPick: (BridgeHint) -> Unit, onSettings: () -> Unit, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    if (hints.isEmpty() && !none) return
    Column(modifier = modifier.fillMaxWidth()) {
        SectionHeader("Other networks")
        hints.forEach { h ->
            val active = h.status == BridgeStatus.Active
            HintRow(
                icon = networkIcon(h.net) ?: NIcons.NetOther,
                title = h.example,
                meta = if (active) "Through your ${h.label} bridge" else "Your ${h.label} bridge: ${h.status.label.lowercase()}",
                onClick = { onPick(h) },
                mono = true,
                dim = !active,
            )
        }
        if (none) {
            HintRow(NIcons.Plus, Bridges.NO_BRIDGES, "Then type matrix/…, discord/… or whatsapp/… here", onClick = onSettings, chevron = true)
        }
    }
}

@Composable
private fun HintRow(icon: NIcons, title: String, meta: String, onClick: () -> Unit, mono: Boolean = false, dim: Boolean = false, chevron: Boolean = false) {
    val c = Nilaya.colors
    Row(
        modifier = Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick).padding(horizontal = 16.dp, vertical = 10.dp).alpha(if (dim) 0.7f else 1f),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Box(Modifier.size(40.dp).clip(CircleShape).background(c.surface2), contentAlignment = Alignment.Center) {
            NIcon(icon, tint = c.muted, size = 22.dp)
        }
        Column(Modifier.weight(1f)) {
            NText(title, style = if (mono) Nilaya.type.bodyLarge.copy(fontFamily = FontFamily.Monospace) else Nilaya.type.bodyLarge, maxLines = 1)
            NText(meta, style = Nilaya.type.body, color = c.muted, maxLines = 2)
        }
        if (chevron) NChevron()
    }
}

/**
 * `net/…` in New chat: one row for the person's bridge to that network, with the lock a new chat starts with;
 * tapping opens the chat, with a progress line while the bridge is asked and its answer in place if it fails.
 */
@Composable
fun BridgedPick(
    target: String,
    state: BridgedState,
    onOpen: () -> Unit,
    onRetryLookup: () -> Unit,
    onSettings: () -> Unit,
    note: String? = null,
    modifier: Modifier = Modifier,
) {
    val c = Nilaya.colors
    Column(modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        when (state) {
            BridgedState.Looking -> Row(
                modifier = Modifier.fillMaxWidth().height(88.dp).clip(RoundedCornerShape(16.dp)).border(1.dp, c.border, RoundedCornerShape(16.dp)).padding(16.dp),
                horizontalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                NSkeleton(Modifier.size(40.dp), circle = true)
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    NSkeleton(Modifier.size(180.dp, 12.dp))
                    NSkeleton(Modifier.size(140.dp, 10.dp))
                }
            }
            is BridgedState.LookupFailed -> {
                NBanner(state.message, tone = NTone.Danger, action = "Try again", onAction = onRetryLookup)
            }
            is BridgedState.Found -> RowCard(state.row, onClick = if (state.row.available) onOpen else null) {
                if (!state.row.available && state.row.settings) SettingsLink(onSettings)
            }
            is BridgedState.Asking -> RowCard(state.row, onClick = null) {
                Row(
                    modifier = Modifier.semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite },
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Box(Modifier.size(16.dp).clip(CircleShape).border(2.dp, c.accent, CircleShape))
                    NText(Bridges.askingText(state.row.label), style = Nilaya.type.bodyStrong, color = c.accent)
                }
            }
            is BridgedState.Failed -> RowCard(state.row, onClick = null) {
                Row(
                    modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(c.errorContainer).padding(12.dp)
                        .semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite },
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    NIcon(NIcons.Alert, tint = c.danger, size = 20.dp)
                    NText(state.error.message, style = Nilaya.type.body, modifier = Modifier.weight(1f))
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (state.error.retry) NButton("Try again", onClick = onOpen, style = NButtonStyle.Secondary, icon = NIcons.Refresh, compact = true)
                    if (state.error.settings) SettingsLink(onSettings)
                }
            }
        }
        note?.let { NMeta(it, modifier = Modifier.padding(horizontal = 4.dp)) }
        if (state is BridgedState.Found && state.row.available) {
            NMeta(
                "Your bridge looks “${target.substringAfter('/')}” up on ${state.row.label}. You can also type a channel or group it knows.",
                modifier = Modifier.padding(horizontal = 4.dp),
            )
        }
    }
}

@Composable
private fun SettingsLink(onSettings: () -> Unit) =
    NButton("Settings › Bridges", onClick = onSettings, style = NButtonStyle.Secondary, icon = NIcons.Sliders, compact = true)

/** The row's card: the network badge, the address, how it goes, the lock pill; [extra] below. */
@Composable
private fun RowCard(row: BridgeRow, onClick: (() -> Unit)?, extra: @Composable ColumnScope.() -> Unit = {}) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(16.dp)
    Column(
        modifier = Modifier.fillMaxWidth().clip(shape).background(c.surface).border(1.dp, c.border, shape)
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClickLabel = "Open the chat", onClick = onClick) else Modifier)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            Box(Modifier.size(44.dp).clip(CircleShape).background(c.surface2).alpha(if (row.available) 1f else 0.62f), contentAlignment = Alignment.Center) {
                NIcon(networkIcon(row.net) ?: NIcons.NetOther, tint = c.fg, size = 24.dp)
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                NText(row.addr, style = Nilaya.type.bodyLargeStrong.copy(fontFamily = FontFamily.Monospace), maxLines = 2)
                NText(row.line, style = Nilaya.type.body, color = c.muted)
            }
            if (onClick != null) NChevron()
        }
        if (row.available) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                NText("New chat starts", style = Nilaya.type.meta, color = c.muted)
                ConvLevelPill(row.level)
            }
        } else {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                NIcon(NIcons.Block, tint = c.muted, size = 16.dp)
                NText(row.code?.let(::codeLabel) ?: "Not available", style = Nilaya.type.body, color = c.muted)
            }
        }
        extra()
    }
}

private fun codeLabel(code: String): String = when (code) {
    "bridge.none" -> "No bridge for this network"
    "bridge.pending" -> "Waiting for admin approval"
    "bridge.offline" -> "Bridge paused"
    "reach.denied" -> "Outside your account's reach"
    else -> "Not available"
}

/**
 * The state machine behind [BridgedPick] for [target]: a lookup 400 ms after the last keystroke, then opening on
 * request. [opened] gets the chat's id. [autoOpen] opens as soon as the row is found (renders only).
 */
class BridgedPicker(private val access: BridgeAccess, private val opened: (String) -> Unit) {
    var state by mutableStateOf<BridgedState>(BridgedState.Looking)
        private set
    var attempt by mutableIntStateOf(0)
        private set

    fun retryLookup() { attempt++ }

    suspend fun lookUp(target: String) {
        state = BridgedState.Looking
        delay(400)
        state = try {
            BridgedState.Found(Bridges.bridgeRow(access.lookup(target)))
        } catch (e: CancellationException) {
            throw e
        } catch (e: HfcpException) {
            if (e.code == "rate_limited") BridgedState.LookupFailed("Too many lookups. Wait a moment and try again.") else BridgedState.LookupFailed(e.userMessage("your server"))
        } catch (e: Exception) {
            BridgedState.LookupFailed(e.userMessage("your server"))
        }
    }

    suspend fun open(target: String) {
        val row = when (val s = state) {
            is BridgedState.Found -> s.row
            is BridgedState.Failed -> s.row
            else -> return
        }
        if (!row.available) return
        state = BridgedState.Asking(row)
        state = try {
            opened(access.open(target))
            BridgedState.Found(row)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            BridgedState.Failed(row, Bridges.openError(e, row.label))
        }
    }
}

// ------------------------------------------------------------------------------------------------ Settings › Bridges

/**
 * Settings › Bridges: the person's bridges with their status and lock, Add bridge, and each bridge's token, pause and
 * delete. [initialAdd] opens the form for that network, [initialToken] shows a token as just made (renders).
 */
@Composable
fun BridgesScreen(
    access: BridgeAccess?,
    onBack: () -> Unit,
    initialAdd: String? = null,
    initialToken: NewBridge? = null,
    /** Opens the login form of the built-in bridge for this network (renders). */
    initialBuiltinForm: String? = null,
    /** The store, for each bridge's live state (its user's presence) and the people in its direct chats. */
    store: com.amolven.homewren.core.state.ChatStore? = null,
    onOpenChat: (String) -> Unit = {},
) {
    val c = Nilaya.colors
    val version = store?.version?.collectAsState()?.value
    val scope = rememberCoroutineScope()
    var list by remember { mutableStateOf<List<Bridge>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var adding by remember { mutableStateOf(initialAdd != null) }
    var token by remember { mutableStateOf(initialToken) }
    var open by remember { mutableStateOf<Bridge?>(null) }
    var busy by remember { mutableStateOf(false) }
    // Built-in bridges: the networks offered, each card's notice, whose login form is open, which one is working.
    var offers by remember { mutableStateOf<List<BuiltinOffer>>(emptyList()) }
    val notices = remember { mutableStateMapOf<String, BuiltinNotice>() }
    val forms = remember { mutableStateMapOf<String, Boolean>().apply { initialBuiltinForm?.let { put(it, true) } } }
    var working by remember { mutableStateOf<String?>(null) }

    suspend fun load() {
        try {
            list = access?.bridges().orEmpty()
            offers = access?.builtins().orEmpty()
            error = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.userMessage("your server")
            if (list == null) list = emptyList()
        }
    }

    /** Runs a built-in bridge's action for [net]: its errors go on its card, in the person's words. */
    fun builtin(net: String, block: suspend () -> Unit) {
        working = net
        notices.remove(net)
        scope.launch {
            try {
                block()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                notices[net] = BuiltinNotice(error = Builtin.loginError(e, Networks.label(net)))
            } finally {
                try { load() } catch (e: CancellationException) { throw e } catch (_: Exception) {}
                working = null
            }
        }
    }
    LaunchedEffect(access) { load() }

    fun act(block: suspend () -> Unit) {
        busy = true
        error = null
        scope.launch {
            try {
                block()
                load()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = e.userMessage("your server")
            } finally {
                busy = false
            }
        }
    }

    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.TopCenter) {
        Column(modifier = Modifier.widthIn(max = 720.dp).fillMaxSize()) {
            NAppBar(if (adding) "Add a bridge" else "Bridges", onBack = { if (adding) adding = false else onBack() })
            Column(
                modifier = Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(bottom = 16.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp), tone = NTone.Danger) }
                if (adding) {
                    AddBridgeForm(
                        initialNet = initialAdd ?: "matrix",
                        taken = list.orEmpty().filter { !it.deleted }.map { it.net }.toSet(),
                        busy = busy,
                        onCancel = { adding = false },
                        onCreate = { net, name, federated, reaches ->
                            act {
                                val made = access?.create(net, name, federated, reaches) ?: return@act
                                token = made
                                adding = false
                            }
                        },
                    )
                    return@Column
                }
                token?.let { t -> TokenOnce(t, access?.apiBase.orEmpty(), onDone = { token = null }) }
                NMeta(
                    "A bridge connects one of your accounts on another network to this server, so you can chat with people there " +
                        "from here: type matrix/…, discord/… or whatsapp/… in New chat. " +
                        if (offers.isNotEmpty()) "Built-in ones run on this server; others run as a separate program that you set up. Each works only for you."
                        else "It runs as a separate program that you set up, and it works only for you.",
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
                )
                // Built-in bridges (§10.10): set up here, with a password used once.
                if (offers.isNotEmpty()) SectionHeader("Built in")
                offers.forEach { o ->
                    val net = o.net
                    BuiltinBridgeCard(
                        offer = o,
                        busy = working == net,
                        notice = notices[net],
                        formOpen = forms[net] == true,
                        onOpenForm = { forms[net] = it; if (it) notices.remove(net) },
                        onConnect = { account, homeserver, password, recovery ->
                            builtin(net) {
                                val a = access ?: return@builtin
                                val made = o.bridge ?: a.createBuiltin(net, account, homeserver.ifBlank { null })
                                if (made.needsApproval) {
                                    // It can't log in until an admin approves it; the password is dropped, asked again then.
                                    notices[net] = BuiltinNotice(info = Builtin.approvalLine(made) + " Then log in here.")
                                    return@builtin
                                }
                                forms[net] = true // stays open if the login fails
                                val r = a.login(made.id, password, homeserver.ifBlank { null }, recovery.ifBlank { null })
                                forms[net] = false
                                r.warning?.let { notices[net] = BuiltinNotice(warning = Bridges.sentence(it)) }
                            }
                        },
                        onLogin = { password, homeserver, recovery ->
                            builtin(net) {
                                val b = o.bridge ?: return@builtin
                                val r = access?.login(b.id, password, homeserver.ifBlank { null }, recovery.ifBlank { null }) ?: return@builtin
                                forms[net] = false
                                r.warning?.let { notices[net] = BuiltinNotice(warning = Bridges.sentence(it)) }
                            }
                        },
                        onLogout = { builtin(net) { o.bridge?.let { access?.logout(it.id) } } },
                        onDelete = { builtin(net) { o.bridge?.let { access?.delete(it.id) }; forms.remove(net) } },
                        onResume = { builtin(net) { o.bridge?.let { access?.setPaused(it.id, false) } } },
                    )
                }
                SectionHeader(if (offers.isNotEmpty()) "Bridges you run" else "Your bridges")
                val bridges = list
                // Built-in bridges are on their cards above; the rest are listed here.
                val external = bridges.orEmpty().filter { !it.deleted && !Builtin.isBuiltin(it) }
                when {
                    bridges == null -> NMeta("Loading…", modifier = Modifier.padding(horizontal = 16.dp))
                    external.isEmpty() -> NMeta(if (offers.isNotEmpty()) "None yet." else "You have no bridges yet.", modifier = Modifier.padding(horizontal = 16.dp))
                    else -> external.forEach { b ->
                        val live = remember(version, b.user) { store?.presenceOf(b.user) }
                        BridgeListRow(b, running = Bridges.running(b, live), onClick = { open = b })
                    }
                }
                NButton(
                    if (offers.isNotEmpty() || external.isNotEmpty()) "Connect another bridge…" else "Add a bridge", onClick = { adding = true }, icon = NIcons.Plus, style = NButtonStyle.Secondary,
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp), enabled = access != null,
                )
                if (store != null) SharedLines(remember(version) { store.lines }, store::personName) { access?.myUsage().orEmpty() }
                // Each bridge's people: the bridged person of every direct portal chat, each opening its chat.
                if (store != null) bridges.orEmpty().filter { !it.deleted }.forEach { b ->
                    val label = Networks.label(b.net)
                    val people = remember(version, b.net) { store.bridgedPeople(b.net) }
                    SectionHeader("People on $label")
                    if (people.isEmpty()) {
                        NMeta("No chats yet. Type ${b.net}/… in New chat to start one.", modifier = Modifier.padding(horizontal = 16.dp))
                    }
                    people.forEach { (e, m) ->
                        val name = store.memberName(m)
                        com.amolven.nilaya.ui.NListRow(
                            title = name,
                            meta = Bridges.addrLine(m.addr, store.discovery?.domain),
                            leading = {
                                val shows = remember(version, m.addr) { store.presenceOf(m.addr, m.kind, m.network) }
                                PersonAvatar(name, m.avatarUrl, m.avatar, size = 40.dp, key = m.addr, network = b.net, presence = shows)
                            },
                            onClick = { onOpenChat(e.id) },
                        )
                    }
                }
            }
        }
    }

    open?.let { b ->
        BridgeDialog(
            b,
            busy = busy,
            onDismiss = { open = null },
            onToken = { open = null; act { token = access?.newToken(b.id) } },
            onPause = { paused -> open = null; act { access?.setPaused(b.id, paused) } },
            onDelete = { open = null; act { access?.delete(b.id) } },
            lines = {
                if (access != null) LinePeople(
                    b, store?.let { it::personName } ?: { it },
                    LineActions(remove = { l, addr -> access.removeFromLine(b.id, l.id, addr) }, usage = { access.usage(b.id) }),
                ) {
                    load()
                    open = list?.firstOrNull { it.id == b.id }
                }
            },
        )
    }
}

/** One bridge: its network's glyph, name, status and the lock its chats start with. */
@Composable
private fun BridgeListRow(b: Bridge, running: Boolean, onClick: () -> Unit) {
    val c = Nilaya.colors
    val status = Bridges.status(b)
    Row(
        modifier = Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = "Manage ${b.name}", onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Box(Modifier.size(40.dp).clip(CircleShape).background(c.surface2), contentAlignment = Alignment.Center) {
            NIcon(networkIcon(b.net) ?: NIcons.NetOther, tint = c.fg, size = 22.dp)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            // The name may shorten, the `net/…` it answers never does.
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                NText(b.name.ifBlank { Networks.label(b.net) }, style = Nilaya.type.bodyLargeStrong, maxLines = 1, modifier = Modifier.weight(1f, fill = false))
                NText("${b.net}/…", style = Nilaya.type.meta.copy(fontFamily = FontFamily.Monospace), color = c.muted, maxLines = 1)
            }
            // An active bridge says whether its program is running; any other says why it can't.
            if (status == BridgeStatus.Active) RunningLine(running) else StatusTag(status)
        }
        ConvLevelPill(Bridges.level(b))
    }
}

/** "Running" with the online disc, or "Not running" with the offline ring (presence's shapes, no lock colour). */
@Composable
fun RunningLine(running: Boolean) {
    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
        com.amolven.nilaya.ui.NPresenceDot(
            if (running) com.amolven.nilaya.ui.NPresence.Online else com.amolven.nilaya.ui.NPresence.Offline,
            size = 10.dp, ringWidth = 0.dp,
        )
        NText(if (running) "Running" else "Not running", style = Nilaya.type.meta, color = Nilaya.colors.muted, maxLines = 1)
    }
}

@Composable
private fun StatusTag(status: BridgeStatus) {
    val c = Nilaya.colors
    when (status) {
        BridgeStatus.Active -> NTag(status.label, bg = c.accentSoft, fg = c.onAccentSoft)
        BridgeStatus.Approval -> NTag(status.label, bg = c.warnContainer, fg = c.fg)
        else -> NTag(status.label)
    }
}

/** A bridge's details and actions, each confirmed. */
@Composable
private fun BridgeDialog(b: Bridge, busy: Boolean, onDismiss: () -> Unit, onToken: () -> Unit, onPause: (Boolean) -> Unit, onDelete: () -> Unit, lines: @Composable () -> Unit = {}) {
    val c = Nilaya.colors
    var confirm by remember { mutableStateOf<String?>(null) }
    val name = b.name.ifBlank { Networks.label(b.net) }
    when (confirm) {
        "token" -> NDialog(onDismiss = { confirm = null }, title = "New token for $name?") {
            NMeta("The old token stops working at once. Put the new one in the bridge’s configuration and restart it.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirm = null }, style = NButtonStyle.Text)
                NButton("New token", onClick = onToken)
            }
        }
        "pause" -> NDialog(onDismiss = { confirm = null }, title = "Pause $name?") {
            NMeta("Its token stops working until you resume it. Your chats on ${Networks.label(b.net)} stay, but nothing goes through.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirm = null }, style = NButtonStyle.Text)
                NButton("Pause", onClick = { onPause(true) }, style = NButtonStyle.Danger)
            }
        }
        "delete" -> NDialog(onDismiss = { confirm = null }, title = "Delete $name?") {
            NMeta("People from ${Networks.label(b.net)} leave your chats with them. Messages already sent stay. You can add a new ${Networks.label(b.net)} bridge later.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirm = null }, style = NButtonStyle.Text)
                NButton("Delete", onClick = onDelete, style = NButtonStyle.Danger)
            }
        }
        else -> NDialog(onDismiss = onDismiss, title = name) {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                NFactRow("Status") { StatusTag(Bridges.status(b)) }
                NFactRow("New chats") { ConvLevelPill(Bridges.level(b)) }
                NFactRow("In New chat") { NText("${b.net}/…", style = Nilaya.type.body.copy(fontFamily = FontFamily.Monospace)) }
                if (b.reaches.isNotEmpty()) NFactRow("Connects to") { NText(b.reaches.joinToString(", ") { it.host }, style = Nilaya.type.body) }
                val refused = Bridges.refusedHosts(b.reaches)
                if (b.needsApproval) {
                    NMeta(
                        "${refused.joinToString(", ") { it.host }.ifEmpty { "A host it reaches" }} is a company Chat refuses, so an admin " +
                            "has to approve this bridge before it works.",
                        color = c.fg,
                    )
                }
                b.note?.let { NMeta(it, color = c.fg) }
                if (b.relaysHousehold) NMeta("It also carries messages from people in your household you add to its group chats, labelled with their names.")
                lines()
            }
            Column(modifier = Modifier.padding(top = 12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (Builtin.canReissueToken(b)) NButton("New token", onClick = { confirm = "token" }, style = NButtonStyle.Text, icon = NIcons.Key, enabled = !busy)
                if (b.disabled) NButton("Resume", onClick = { onPause(false) }, style = NButtonStyle.Text, icon = NIcons.Refresh, enabled = !busy)
                else NButton("Pause", onClick = { confirm = "pause" }, style = NButtonStyle.Text, icon = NIcons.Timer, enabled = !busy)
                NButton("Delete", onClick = { confirm = "delete" }, style = NButtonStyle.Text, icon = NIcons.Trash, enabled = !busy)
                NButton("Close", onClick = onDismiss, style = NButtonStyle.Text)
            }
        }
    }
}

/** The token, shown once, with Copy, and the command that runs the bridge with it. */
@Composable
fun TokenOnce(made: NewBridge, apiBase: String, onDone: () -> Unit) {
    val c = Nilaya.colors
    @Suppress("DEPRECATION")
    val clipboard = androidx.compose.ui.platform.LocalClipboardManager.current
    val b = made.bridge
    val label = Networks.label(b.net)
    val secret = made.credential
    val command = Bridges.runCommand(b.net, apiBase, secret)
    Column(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp).clip(RoundedCornerShape(16.dp))
            .background(c.accentSoft).border(1.dp, c.accent, RoundedCornerShape(16.dp)).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        NText("Your $label bridge’s ${if (made.token != null) "token" else "secret"}", style = Nilaya.type.bodyLargeStrong, color = c.onAccentSoft)
        NText("Shown once. Copy it into the bridge’s configuration now; if you lose it, make a new one.", style = Nilaya.type.body, color = c.onAccentSoft)
        Code(secret)
        NButton("Copy token", onClick = { clipboard.setText(androidx.compose.ui.text.AnnotatedString(secret)) }, style = NButtonStyle.Secondary, icon = NIcons.Copy, compact = true)
        NText("Run it with", style = Nilaya.type.bodyStrong, color = c.onAccentSoft, modifier = Modifier.padding(top = 4.dp))
        Code(command)
        Bridges.configNote(b.net, apiBase).takeIf { it.isNotEmpty() }?.let { NText(it, style = Nilaya.type.body, color = c.onAccentSoft) }
        NButton("Copy command", onClick = { clipboard.setText(androidx.compose.ui.text.AnnotatedString(command)) }, style = NButtonStyle.Secondary, icon = NIcons.Copy, compact = true)
        NText("Setup: ${Bridges.readmeFor(b.net)}", style = Nilaya.type.meta, color = c.onAccentSoft)
        if (b.needsApproval) {
            NText(
                "An admin has to approve it before it works: it reaches ${Bridges.refusedHosts(b.reaches).joinToString(", ") { it.host }.ifEmpty { "a refused host" }}.",
                style = Nilaya.type.body, color = c.onAccentSoft,
            )
        }
        NButton("Done", onClick = onDone, modifier = Modifier.align(Alignment.End), compact = true)
    }
}

@Composable
private fun Code(text: String) {
    val c = Nilaya.colors
    NText(
        text, style = Nilaya.type.body.copy(fontFamily = FontFamily.Monospace),
        modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)).background(c.bg).padding(horizontal = 12.dp, vertical = 10.dp),
    )
}

/** Add a bridge: the network, its name, the hosts it reaches (prefilled), and what that means for the lock. */
@Composable
private fun AddBridgeForm(
    initialNet: String,
    taken: Set<String>,
    busy: Boolean,
    onCancel: () -> Unit,
    onCreate: (net: String, name: String, federated: Boolean, reaches: List<String>) -> Unit,
) {
    val c = Nilaya.colors
    val known = Bridges.presetOf(initialNet)
    var choice by remember { mutableStateOf(known?.net ?: "other") }
    var code by remember { mutableStateOf(if (known == null) initialNet else "") }
    var name by remember { mutableStateOf(known?.name.orEmpty()) }
    var homeserver by remember { mutableStateOf("") }
    var hosts by remember { mutableStateOf(known?.reaches?.joinToString(", ").orEmpty()) }
    var federated by remember { mutableStateOf(known?.federated ?: false) }
    var provider by remember { mutableStateOf<String?>(null) }

    fun pick(net: String) {
        choice = net
        val p = Bridges.presetOf(net)
        name = p?.name.orEmpty()
        hosts = p?.reaches?.joinToString(", ").orEmpty()
        federated = p?.federated ?: false
        provider = null
    }

    val preset = Bridges.presetOf(choice)
    val net = if (preset != null) preset.net else code.trim().lowercase()
    val reaches = if (preset?.askHomeserver == true) listOf(Bridges.homeserverHost(homeserver)).filter { it.isNotEmpty() } else Bridges.hostsOf(hosts)
    val classified = classifyHosts(reaches)
    val level = Bridges.level(federated, classified, net = net)
    val refused = Bridges.refusedHosts(classified)
    val netOk = Bridges.NET_RE.matches(net)
    val dup = net in taken
    val ready = netOk && !dup && name.isNotBlank() && ((preset?.askHomeserver != true && preset?.askProvider != true) || reaches.isNotEmpty()) && !busy

    Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
        NSectionLabel("Network", Modifier.padding(top = 8.dp))
        val options = Bridges.PRESETS.map { it.net to it.name } + ("other" to "Other")
        options.chunked(2).forEach { pair ->
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                pair.forEach { (n, label) -> NChoiceCell(label, selected = choice == n, modifier = Modifier.weight(1f)) { pick(n) } }
            }
        }
        if (preset == null) {
            NTextField(
                code, { code = it.lowercase().trim() }, label = "Network code", placeholder = "signal",
                helper = "Lowercase letters, digits and dashes. People there get addresses like $net/… here.".takeIf { netOk } ?: "Lowercase letters, digits and dashes, like signal or irc.",
                error = if (dup) "You already have a bridge for $net." else null,
            )
        } else if (dup) {
            NBanner("You already have a ${preset.name} bridge. Delete it first to set up another.", tone = NTone.Warning)
        }
        NTextField(name, { name = it }, label = "Name", placeholder = preset?.name ?: "Signal", helper = "What you and the people you chat with see.")
        if (preset?.askHomeserver == true) {
            NTextField(
                homeserver, { homeserver = it }, label = "Your homeserver", placeholder = "matrix.example.org",
                helper = "Where your Matrix account lives. The bridge connects only there.",
            )
        } else {
            if (preset?.askProvider == true) {
                NSectionLabel("Who holds the number")
                Bridges.PHONE_PROVIDERS.chunked(2).forEach { pair ->
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        pair.forEach { p -> NChoiceCell(p.name, selected = provider == p.name, modifier = Modifier.weight(1f)) { provider = p.name; hosts = p.hosts.joinToString(", ") } }
                    }
                }
                NMeta("The company sees every call and text on this number, like any phone company. An admin also has to allow this bridge to carry calls.")
            }
            NTextField(
                hosts, { hosts = it }, label = "Hosts it connects to", placeholder = "chat.example.com",
                helper = "Separated by commas. Your statement: the server can’t check it, but it sets the lock of these chats.",
            )
        }
        if (preset == null) NSwitchRow("Federated network", federated, { federated = it }, meta = "Each person picks their own server, like Matrix or XMPP")
        // What it will mean.
        Column(
            modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(c.surface).border(1.dp, c.border, RoundedCornerShape(16.dp)).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                NText("Chats through it start", style = Nilaya.type.body, color = c.muted)
                ConvLevelPill(level)
            }
            if (refused.isNotEmpty()) {
                NText(
                    "${refused.joinToString(", ") { it.host }} ${if (refused.size == 1) "is a company" else "are companies"} Chat refuses " +
                        "(${refused.first().category?.let(::categoryShort) ?: "listed"}). An admin has to approve this bridge before it works.",
                    style = Nilaya.type.body,
                )
            } else {
                NText(
                    if (federated) "Each chat also names the servers taking part, and may get a worse lock when one of them is run by a company."
                    else if (net == com.amolven.homewren.core.api.Phone.TEL) "The phone company can hear every call and read every text."
                    else "Messages go to ${Networks.label(net.ifEmpty { "other" })}’s servers, which see them.",
                    style = Nilaya.type.body, color = c.muted,
                )
            }
        }
        NButtonRow(modifier = Modifier.padding(top = 4.dp)) {
            NButton("Cancel", onClick = onCancel, style = NButtonStyle.Text)
            NButton(if (busy) "Adding…" else "Add bridge", onClick = { onCreate(net, name.trim(), federated, reaches) }, enabled = ready)
        }
    }
}

private fun categoryShort(category: String): String = when (category) {
    "platforms" -> "a platform run by one company"
    "platforms-e2ee" -> "an encrypted service run by one company"
    "bigtech" -> "big tech"
    else -> category
}

// ------------------------------------------------------------------------------------------------ renders

/**
 * Fake answers for renders: Alice has a Matrix bridge (her own homeserver: yellow), a Discord bridge (red), a
 * WhatsApp bridge waiting for an admin, and a paused Telegram bridge. `matrix/…` and `discord/…` look up; `signal/…`
 * has no bridge; opening `discord/999…` finds nobody, `matrix/slow…` never answers.
 */
class PreviewBridges(private val mine: List<Bridge> = PREVIEW_MINE, private val offers: List<BuiltinOffer> = emptyList()) : BridgeAccess {
    override val apiBase = "https://chat.alice.home/v1"
    override suspend fun bridges() = mine
    override suspend fun lookup(target: String): LookupOption {
        val net = Bridges.parseBridged(target)?.net.orEmpty()
        val b = mine.firstOrNull { it.net == net }
        val label = Networks.label(net)
        return when {
            b == null -> LookupOption(net, target, "bridge", "platform", available = false, code = "bridge.none")
            b.needsApproval -> LookupOption(net, target, "bridge", Bridges.level(b).wire, available = false, code = "bridge.pending", bridge = LookupBridge(b.id, b.name, net, b.user))
            b.disabled -> LookupOption(net, target, "bridge", Bridges.level(b).wire, available = false, code = "bridge.offline", bridge = LookupBridge(b.id, b.name, net, b.user))
            else -> LookupOption(
                net, target, "bridge", Bridges.level(b).wire, available = true, preferred = true, why = "Through your $label bridge.",
                bridge = LookupBridge(b.id, b.name, net, b.user, Bridges.level(b).wire),
            )
        }
    }
    override suspend fun open(target: String): String {
        if (target.startsWith("matrix/slow")) kotlinx.coroutines.awaitCancellation()
        throw HfcpException(404, "bridge.not_found", "Your Discord bridge found no user or channel 999 999 that it shares a server with.")
    }
    override suspend fun create(net: String, name: String, federated: Boolean, reaches: List<String>) = PREVIEW_TOKEN
    override suspend fun setPaused(id: String, paused: Boolean) = mine.first { it.id == id }.copy(disabled = paused)
    override suspend fun newToken(id: String) = PREVIEW_TOKEN
    override suspend fun delete(id: String) = Unit
    override suspend fun builtins() = offers
    override suspend fun createBuiltin(net: String, account: String, homeserver: String?) = builtinBridge("logged_out", device = null).copy(builtin = BuiltinInfo("matrix", account))
    override suspend fun login(id: String, password: String, homeserver: String?, recovery: String?): BuiltinAnswer =
        throw HfcpException(400, "bridge.login", "Matrix didn't accept that password for @alice:alice.home.")
    override suspend fun logout(id: String) = builtinBridge("logged_out", device = null)

    companion object {
        /** What the server says about its built-in Matrix bridge. */
        const val MATRIX_ABOUT = "Your own Matrix account, run by this server: its rooms and direct chats appear in the app, end-to-end encrypted rooms included."

        /** Alice's built-in Matrix bridge in [state], on her own homeserver. */
        fun builtinBridge(state: String, device: String? = "HFCPBRIDGE7Q", verified: Boolean = true, note: String? = null, disabled: Boolean = false) = Bridge(
            "b_mx", "matrix", "Matrix", owner = "alice", user = "*matrix/alice", federated = true,
            reaches = listOf(ReachedHost("alice.home"), ReachedHost("matrix.alice.home")), connected = state == "running", disabled = disabled,
            builtin = BuiltinInfo(
                module = "matrix", account = "@alice:alice.home", server = device?.let { "https://matrix.alice.home" }, device = device,
                state = state, note = note, verified = verified && device != null,
            ),
        )

        /** `GET /me/bridges/builtin` with [bridge] (null: not set up yet). */
        fun builtinOffer(bridge: Bridge?, available: Boolean = true, why: String? = null) =
            BuiltinOffer("matrix", "Matrix", federated = true, about = MATRIX_ABOUT, available = available, why = why, bridge = bridge)

        private val discordHosts = listOf("discord.com", "gateway.discord.gg", "cdn.discordapp.com", "media.discordapp.net")
            .map { ReachedHost(it, "platforms", "refuse", "compromised") }
        val PREVIEW_MINE = listOf(
            Bridge("b_matrix", "matrix", "Matrix", owner = "alice", user = "*matrix/alice", federated = true, reaches = listOf(ReachedHost("matrix.alice.home"))),
            Bridge("b_discord", "discord", "Discord", owner = "alice", user = "*discord/alice", reaches = discordHosts, allowRefused = true, relaysHousehold = true),
            Bridge(
                "b_whatsapp", "whatsapp", "WhatsApp", owner = "alice", user = "*whatsapp/alice",
                reaches = listOf(ReachedHost("web.whatsapp.com", "bigtech", "refuse", "compromised"), ReachedHost("*.whatsapp.net", "bigtech", "refuse", "compromised")),
                needsApproval = true,
            ),
            Bridge("b_telegram", "telegram", "Telegram", owner = "alice", user = "*telegram/alice", reaches = listOf(ReachedHost("telegram.alice.home")), disabled = true),
        )
        val PREVIEW_TOKEN = NewBridge(
            Bridge("b_discord", "discord", "Discord", owner = "alice", user = "*discord/alice", reaches = discordHosts, needsApproval = true),
            token = "hfcp_bridge_7Kq2xV9mR4tYc8LpZ3nW6bHd",
        )
    }
}
