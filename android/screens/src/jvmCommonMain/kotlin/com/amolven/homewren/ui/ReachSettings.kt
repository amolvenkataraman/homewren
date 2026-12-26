package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.NewAccounts
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.Children
import com.amolven.homewren.core.api.Child
import com.amolven.homewren.core.api.AccountLimits
import com.amolven.homewren.core.api.AdminUser
import com.amolven.homewren.core.api.ContactRules
import com.amolven.homewren.core.api.Reaches
import com.amolven.homewren.core.api.Reaching
import com.amolven.homewren.core.api.RequestInfo
import com.amolven.homewren.core.api.Strangers
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.state.StatusSharing
import com.amolven.homewren.core.sync.ChatSession
import com.amolven.homewren.session.ChatBase
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NChoiceCell
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NSwitchRow
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/*
 * Reach, contact rules and requests in Settings (spec §6.10): "Who can message me", "Message requests" and, for
 * admins, each account's reach. Built from the design's list rows and choice cells; no new styling.
 */

/** "Your status": whether it also shows on other servers and networks (§6.12), and where. */
@Composable
fun StatusSharingPage(cs: ChatSession?, host: String) {
    val scope = rememberCoroutineScope()
    var sharing by remember { mutableStateOf<StatusSharing?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(cs) { if (cs != null) guarded(host, { error = it }) { sharing = cs.api.statusSharing() } }
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
        val s = sharing
        if (s != null) {
            StatusSharingContent(s) { on -> scope.launch { guarded(host, { error = it }) { cs?.api?.setStatusSharing(on)?.let { sharing = it } } } }
        } else if (error == null) {
            NMeta("Loading…", modifier = Modifier.padding(16.dp))
        }
    }
}

/** [StatusSharingPage] without a server: the switch, and each connection with its lock and whether the status goes there. */
@Composable
fun StatusSharingContent(s: StatusSharing, onChange: (Boolean) -> Unit) {
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        NSwitchRow("Show on other servers and networks", s.enabled, onChange)
        NMeta(
            "People you have a chat with see whether you're online, away or in do not disturb. Never over an amber or red lock. Invisible looks like offline.",
            modifier = Modifier.padding(horizontal = 16.dp),
        )
        if (s.connections.isNotEmpty()) NSectionLabel("Your connections", Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp))
        s.connections.forEach { c ->
            NListRow(c.name, meta = c.note, leading = { ConvLockBadge(c.lock, size = 40.dp, description = c.lock.label) })
        }
    }
}

/** "Who can message me": per network, strangers, people you talk to, paired servers; and the always-allowed list. */
@Composable
fun WhoCanMessagePage(cs: ChatSession?, host: String) {
    val c = Nilaya.colors
    val scope = rememberCoroutineScope()
    var rules by remember { mutableStateOf<ContactRules?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var adding by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(cs) { if (cs != null) guarded(host, { error = it }) { rules = cs.api.contactRules() } }
    fun patch(network: String, strangers: String? = null, contacts: Boolean? = null, paired: Boolean? = null) {
        scope.launch { guarded(host, { error = it }) { rules = cs?.api?.updateContactRules(network, strangers, contacts, paired) } }
    }

    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
        val r = rules ?: run {
            if (error == null) NMeta("Loading…", modifier = Modifier.padding(16.dp))
            return@Column
        }
        NMeta("Your account reaches: ${Reaches.label(r.reach).replaceFirstChar { it.lowercase() }}. An admin sets this.", modifier = Modifier.padding(horizontal = 16.dp))
        cs?.store?.me?.limits?.lines()?.takeIf { it.isNotEmpty() }?.let { lines ->
            NSectionLabel("Your account’s limits", Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp))
            lines.forEach { NText(it, modifier = Modifier.padding(horizontal = 16.dp)) }
            NMeta("Set by an admin of this server.", modifier = Modifier.padding(horizontal = 16.dp))
        }
        val networks = r.networks.filter { it.reachable }
        if (networks.isEmpty()) NMeta("Only people on this server can message you.", modifier = Modifier.padding(16.dp))
        networks.forEach { n ->
            NSectionLabel(n.label.ifBlank { n.network }, Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp))
            NMeta("People you don't know", modifier = Modifier.padding(horizontal = 16.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp)) {
                Strangers.choices(n.network).forEach { v ->
                    NChoiceCell(Strangers.label(v), selected = n.strangers == v, modifier = Modifier.weight(1f)) { patch(n.network, strangers = v) }
                }
            }
            NSwitchRow("People you already talk to", n.contacts, { patch(n.network, contacts = it) })
            n.paired?.let { p -> NSwitchRow("People on servers paired with yours", p, { patch(n.network, paired = it) }) }
            val mine = r.allow.filter { it.network == n.network }
            mine.forEach { a ->
                NListRow(a.match, meta = "Always let in", icon = NIcons.CheckCircle, trailing = {
                    NIconButton(NIcons.Close, "Remove ${a.match}", onClick = {
                        scope.launch { guarded(host, { error = it }) { cs?.api?.disallowContact(n.network, a.match); rules = cs?.api?.contactRules() } }
                    }, tint = c.muted)
                })
            }
            NListRow("Always let someone in", meta = "An address or a whole domain", icon = NIcons.PersonAdd, onClick = { adding = n.network })
        }
    }
    adding?.let { network ->
        var match by remember { mutableStateOf("") }
        NDialog(onDismiss = { adding = null }, title = "Always let in") {
            NTextField(match, { match = it }, label = "Address or domain", placeholder = "dave@example.com or example.com", modifier = Modifier.fillMaxWidth())
            NButtonRow(modifier = Modifier.padding(top = 8.dp)) {
                NButton("Cancel", onClick = { adding = null }, style = NButtonStyle.Text)
                NButton("Add", enabled = match.isNotBlank(), onClick = {
                    val m = match.trim()
                    adding = null
                    scope.launch { guarded(host, { error = it }) { cs?.api?.allowContact(network, Reaching.displayAddr(m)); rules = cs?.api?.contactRules() } }
                })
            }
        }
    }
}

/** Message requests: who wrote, the first words, and Accept / Decline. Nothing reaches the sender before Accept. */
@Composable
fun RequestsPage(chat: ChatBase, host: String, onOpen: (String) -> Unit) {
    val store = chat.store
    val version by store.version.collectAsState()
    val list = remember(version) { store.requests }
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var deciding by remember { mutableStateOf<RequestInfo?>(null) }
    LaunchedEffect(Unit) { chat.session?.loadRequests() }

    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
        NMeta("People you don't talk to yet. They can't tell whether you've seen their messages until you accept.", modifier = Modifier.padding(horizontal = 16.dp))
        if (list.isEmpty()) NMeta("No requests.", modifier = Modifier.padding(16.dp))
        list.forEach { r ->
            NListRow(
                r.from.displayName.ifBlank { Reaching.displayAddr(r.from.addr) },
                meta = Reaching.requestLine(r),
                icon = NIcons.Person,
                trailing = { r.from.network?.let { NTag(it.uppercase()) } },
                onClick = { deciding = r },
            )
        }
    }
    deciding?.let { r ->
        val who = r.from.displayName.ifBlank { Reaching.displayAddr(r.from.addr) }
        fun decide(accept: Boolean, allow: String? = null) {
            deciding = null
            scope.launch {
                guarded(host, { error = it }) {
                    val cs = chat.session ?: return@guarded
                    if (accept) {
                        cs.acceptRequest(r.conv.id, allow)
                        onOpen(r.conv.id)
                    } else cs.declineRequest(r.conv.id)
                }
            }
        }
        NDialog(onDismiss = { deciding = null }, title = "Message from $who") {
            NMeta(Reaching.displayAddr(r.from.addr))
            r.preview.forEach { p -> NText(p.text, style = Nilaya.type.body, modifier = Modifier.padding(top = 6.dp)) }
            if (r.count > r.preview.size) NMeta("and ${r.count - r.preview.size} more", modifier = Modifier.padding(top = 4.dp))
            Column(modifier = Modifier.padding(top = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                NButton("Accept", onClick = { decide(true) }, modifier = Modifier.fillMaxWidth())
                NButton("Accept and always let $who in", onClick = { decide(true, "addr") }, style = NButtonStyle.Secondary, modifier = Modifier.fillMaxWidth())
                NButton("Decline", onClick = { decide(false) }, style = NButtonStyle.DangerOutlined, modifier = Modifier.fillMaxWidth())
            }
        }
    }
}

/** Admin › People's list: people and bots only, then "3 bridge accounts → Bridges" when there are any. */
@Composable
fun PeopleReachList(
    users: List<AdminUser>?,
    bridgeCount: Int,
    error: String? = null,
    note: String? = null,
    onBridges: () -> Unit = {},
    onEdit: (AdminUser) -> Unit = {},
    /** Addresses of children's accounts: their guardians set who they talk to (§6.13). */
    children: Set<String> = emptySet(),
    /** What new accounts start with (§6.15); null on an older server. */
    newAccounts: NewAccounts? = null,
    onNewAccounts: () -> Unit = {},
) {
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
        note?.let { NText(it, style = Nilaya.type.body, color = Nilaya.colors.success, modifier = Modifier.padding(horizontal = 16.dp)) }
        NMeta("Who each account can talk to. It limits both ways: people outside it can't reach them either.", modifier = Modifier.padding(horizontal = 16.dp))
        if (users == null && error == null) NMeta("Loading…", modifier = Modifier.padding(16.dp))
        users?.filter { it.reach != null && com.amolven.homewren.core.api.Bridges.inPeopleLists(it.addr, it.kind) }?.forEach { u ->
            NListRow(
                u.displayName.ifBlank { u.addr },
                meta = (if (u.addr in children) "Child's account" else Reaches.label(u.reach) + if (u.kind == "bot") " · Bot" else "") +
                    (u.limits?.words()?.takeIf { it.isNotEmpty() }?.let { "\nLimited: " + it.joinToString(", ") } ?: ""),
                icon = if (u.kind == "bot") NIcons.Bot else NIcons.Person, onClick = { onEdit(u) },
            )
        }
        newAccounts?.let { n ->
            val less = listOfNotNull(Reaches.label(n.reach).takeIf { n.reach != Reaches.OPEN }) + n.limits.words()
            NListRow(
                "New accounts", meta = if (less.isEmpty()) "Start without limits" else "Start with: " + less.joinToString(", "),
                icon = NIcons.PersonAdd, trailing = { com.amolven.nilaya.ui.NChevron() }, onClick = onNewAccounts,
            )
        }
        if (bridgeCount > 0) {
            NListRow(
                "$bridgeCount bridge ${if (bridgeCount == 1) "account" else "accounts"}", meta = "Listed under Bridges, not here",
                icon = NIcons.NetBridge, trailing = { com.amolven.nilaya.ui.NChevron() }, onClick = onBridges,
            )
        }
    }
}

/** Admin › Bridges: the built-in bridges (§10.10), then every bridge on the server, whose it is, and whether it runs. */
@Composable
fun AdminBridgesPage(cs: ChatSession?, host: String) {
    val scope = rememberCoroutineScope()
    var list by remember { mutableStateOf<List<com.amolven.homewren.core.api.Bridge>?>(null) }
    var builtin by remember { mutableStateOf<List<com.amolven.homewren.core.api.BuiltinAdmin>>(emptyList()) }
    var users by remember { mutableStateOf<List<AdminUser>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(cs) {
        if (cs == null) return@LaunchedEffect
        guarded(host, { error = it }) {
            builtin = try {
                cs.api.adminBuiltin()
            } catch (e: com.amolven.homewren.core.api.HfcpException) {
                // A server without built-in bridges has no such endpoint.
                if (e.status == 404 || e.status == 405) emptyList() else throw e
            }
            list = cs.api.adminBridges()
            if (builtin.isNotEmpty()) users = cs.api.adminUsers()
        }
    }
    /** Runs a change to [net] and puts the server's answer in place of its entry. */
    fun change(net: String, block: suspend () -> com.amolven.homewren.core.api.BuiltinAdmin?) {
        busy = net
        scope.launch {
            try {
                guarded(host, { error = it }) {
                    val e = block() ?: return@guarded
                    builtin = builtin.map { if (it.net == e.net) e else it }
                    list = cs?.api?.adminBridges() ?: list
                }
            } finally {
                busy = null
            }
        }
    }
    val actions = BuiltinAdminActions(
        mode = { net, m -> change(net) { cs?.api?.updateAdminBuiltin(net, mode = m.wire) } },
        people = { net, addrs -> change(net) { cs?.api?.updateAdminBuiltin(net, people = addrs) } },
        catchup = { net, seconds, events -> change(net) { cs?.api?.updateAdminBuiltin(net, catchupMaxAge = seconds, catchupMaxEvents = events) } },
        restart = { net -> change(net) { cs?.api?.restartBuiltin(net) } },
    )
    val api = cs?.api
    AdminBridgesList(
        list, error, builtin = builtin, users = users, busy = busy, actions = actions,
        onAllowCalls = { b, on ->
            scope.launch {
                guarded(host, { error = it }) {
                    api?.allowCalls(b.id, on)
                    list = api?.adminBridges() ?: list
                }
            }
        },
        lineActions = if (api == null) null else { b ->
            LineActions(
                remove = { l, addr -> api.removeFromLine(b.id, l.id, addr, admin = true) },
                usage = { api.bridgeUsage(b.id, admin = true) },
                add = { l, addr, limit -> api.allowOnLine(b.id, l.id, addr, limit) },
                people = { api.adminUsers() },
            )
        },
        name = cs?.store?.let { it::personName } ?: { it },
        onChanged = { list = api?.adminBridges() ?: list },
    )
}

@Composable
fun AdminBridgesList(
    list: List<com.amolven.homewren.core.api.Bridge>?,
    error: String? = null,
    builtin: List<com.amolven.homewren.core.api.BuiltinAdmin> = emptyList(),
    users: List<AdminUser> = emptyList(),
    busy: String? = null,
    actions: BuiltinAdminActions = BuiltinAdminActions(),
    onAllowCalls: (com.amolven.homewren.core.api.Bridge, Boolean) -> Unit = { _, _ -> },
    lineActions: ((com.amolven.homewren.core.api.Bridge) -> LineActions)? = null,
    name: (String) -> String = { it },
    onChanged: suspend () -> Unit = {},
) {
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
        AdminBuiltinSection(builtin, users, busy, actions)
        if (builtin.isNotEmpty()) NSectionLabel("Every bridge", Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 4.dp))
        NMeta("Each bridge belongs to one person and has an account of its own, named *network/owner.", modifier = Modifier.padding(horizontal = 16.dp))
        if (list == null && error == null) NMeta("Loading…", modifier = Modifier.padding(16.dp))
        if (list?.none { !it.deleted } == true) NMeta("No bridges on this server.", modifier = Modifier.padding(16.dp))
        list?.filter { !it.deleted }?.forEach { b ->
            val status = com.amolven.homewren.core.api.Bridges.status(b)
            NListRow(
                b.name.ifBlank { com.amolven.homewren.core.api.Networks.label(b.net) },
                meta = listOfNotNull(
                    b.user.ifBlank { null }, b.owner?.let { "owner $it" },
                    if (b.builtin != null) "built in" else null,
                    status.takeIf { it != com.amolven.homewren.core.api.BridgeStatus.Active }?.label,
                ).joinToString(" · "),
                icon = NIcons.NetBridge,
                trailing = { RunningLine(com.amolven.homewren.core.api.Bridges.running(b, null)) },
            )
            // Calls through a bridge (§10.11): only an admin turns them on and lets people use a line.
            if (b.builtin == null && (b.lines.isNotEmpty() || b.allowCalls || b.net == com.amolven.homewren.core.api.Phone.TEL)) {
                Column(Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    com.amolven.nilaya.ui.NSwitchRow("Carries calls", b.allowCalls, { onAllowCalls(b, it) }, meta = "It can ring people here and join the calls it carries")
                    lineActions?.let { LinePeople(b, name, it(b), onChanged) }
                }
            }
        }
    }
}

/**
 * For admins: every account, who it can talk to (§6.10), what it may do (§6.15), and children's accounts (§6.13).
 * [open]: the account whose page is shown, [NEW_ACCOUNTS], or null for the list. Lowering reach makes an account leave
 * the chats outside it, so it asks first.
 */
@Composable
fun AccountsPage(cs: ChatSession?, host: String, open: String?, onOpen: (String?) -> Unit, onBridges: () -> Unit = {}) {
    val scope = rememberCoroutineScope()
    var users by remember { mutableStateOf<List<AdminUser>?>(null) }
    var bridgeCount by remember { mutableStateOf(0) }
    var start by remember { mutableStateOf<NewAccounts?>(null) }
    var startError by remember { mutableStateOf(false) }
    LaunchedEffect(cs) {
        // Bridges' own users aren't people: they are counted here and listed under Bridges.
        bridgeCount = try { cs?.api?.adminBridges()?.count { !it.deleted } ?: 0 } catch (e: CancellationException) { throw e } catch (e: Exception) { 0 }
        start = try { cs?.api?.adminSettings()?.newAccounts } catch (e: CancellationException) { throw e } catch (e: Exception) { null }
        startError = start == null
    }
    var error by remember { mutableStateOf<String?>(null) }
    var note by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var confirm by remember { mutableStateOf<Triple<AdminUser, String, AccountLimits>?>(null) }
    LaunchedEffect(cs) { if (cs != null) guarded(host, { error = it }) { users = cs.api.adminUsers() } }
    val children = cs?.store?.let { store -> store.version.collectAsState().let { v -> remember(v.value) { store.children } } }.orEmpty()

    fun save(done: String, block: suspend (HfcpApi) -> String?) {
        busy = true
        scope.launch {
            try {
                guarded(host, { error = it }) {
                    val api = cs?.api ?: return@guarded
                    note = block(api) ?: done
                    users = api.adminUsers()
                    onOpen(null)
                }
            } finally {
                busy = false
            }
        }
    }
    fun set(u: AdminUser, reach: String?, limits: AccountLimits) {
        val name = u.displayName.ifBlank { u.addr }
        save("Saved for $name.") { api ->
            // A bot's messages count as its owner's: it has a reach of its own, and no limits.
            val left = if (u.kind == "bot") api.setReach(u.addr, reach!!).left else api.setLimits(u.addr, reach, limits).left
            if (left.isEmpty()) null else "$name left ${left.size} ${if (left.size == 1) "conversation" else "conversations"}."
        }
    }

    val u = users?.firstOrNull { it.addr == open }
    when {
        open == NEW_ACCOUNTS -> Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
            NMeta(
                "For people you add and people who sign up. Accounts that exist stay as they are. New admins start without limits.",
                modifier = Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp),
            )
            // Never a form that starts from "no limits" because they weren't read yet: saving it would lift them.
            val now = start
            if (now == null) NMeta(if (startError) "Couldn’t read them from $host. Go back and try again." else "Loading…", modifier = Modifier.padding(horizontal = 16.dp))
            else androidx.compose.runtime.key(now) { LimitsForm(now.reach, now.limits, busy, onCancel = { onOpen(null) }) { r, l ->
                save("Saved for new accounts.") { api -> start = api.setNewAccounts(NewAccounts(r ?: Reaches.OPEN, l)).newAccounts; null }
            } }
        }
        open != null && u != null -> AccountPage(
            u, users.orEmpty(), children, cs, host, busy, error, onCancel = { onOpen(null) },
            onSave = { r, l -> if (r != null && Reaches.lowers(u.reach, r)) confirm = Triple(u, r, l) else set(u, r, l) },
        )
        else -> PeopleReachList(
            users, bridgeCount, error, note, onBridges = onBridges, onEdit = { note = null; onOpen(it.addr) }, children = children.map { it.addr }.toSet(), newAccounts = start,
            onNewAccounts = { note = null; onOpen(NEW_ACCOUNTS) },
        )
    }
    confirm?.let { (who, r, l) ->
        ConfirmDialog(
            "Limit ${who.displayName.ifBlank { who.addr }}?",
            "They will leave any conversation with someone outside “${Reaches.label(r).replaceFirstChar { it.lowercase() }}”, here and on other servers.",
            "Change reach", onDismiss = { confirm = null }, danger = true,
        ) { set(who, r, l) }
    }
}

/** [AccountsPage] on what new accounts start with. No account has this name. */
const val NEW_ACCOUNTS = "*new"

/** One account: who it can talk to and what it may do; and making it a child's account. */
@Composable
private fun AccountPage(
    u: AdminUser, users: List<AdminUser>, children: List<Child>, cs: ChatSession?, host: String, busy: Boolean, error: String?, onCancel: () -> Unit,
    onSave: (reach: String?, limits: AccountLimits) -> Unit,
) {
    val child = children.firstOrNull { it.addr == u.addr }
    val actions = rememberChildActions(cs, host)
    var marking by remember { mutableStateOf(false) }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
        // An admin can't be a child's account, and neither can someone's guardian or a bot.
        val guardian = children.any { c -> c.guardians.any { it.addr == u.addr } }
        if (child != null) NListRow(
            "Child's account", meta = "${Children.stageName(child.stage)} · guardians: ${Children.guardians(child, "and")}", icon = NIcons.People, trailing = { com.amolven.nilaya.ui.NChevron() },
            onClick = { marking = true },
        ) else if (!u.admin && u.kind == "person" && !guardian) NListRow(
            "Make it a child's account", meta = "Guardians decide who from outside can talk to them", icon = NIcons.People, trailing = { com.amolven.nilaya.ui.NChevron() }, onClick = { marking = true },
        )
        if (u.kind == "bot") Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            NMeta("Who this bot can talk to. What it sends counts as its owner's.")
            Reaches.all.forEach { r -> OptionCard(Reaches.label(r), null, selected = u.reach == r, enabled = !busy) { if (r != u.reach) onSave(r, AccountLimits()) } }
        } else androidx.compose.runtime.key(u, child != null) {
            LimitsForm(if (child != null) null else u.reach, u.limits ?: AccountLimits(), busy, onCancel, onSave)
        }
    }
    if (marking) MarkChildDialog(u, users, children, cs?.store?.me?.addr, actions, onDone = { marking = false })
}
