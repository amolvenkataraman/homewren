package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Phone
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NSearchField
import com.amolven.nilaya.ui.NFab
import com.amolven.nilaya.ui.NCheckbox
import com.amolven.nilaya.ui.NBanner
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.clickable
import androidx.compose.foundation.background
import com.amolven.homewren.core.api.Bridge
import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.PortalAdd
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.userMessage
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * The server's people (`GET /users`). With [addTo] null: start a chat, direct (one person) or a group (several, with
 * an optional name); an existing direct chat with that person opens instead of a new one (the server returns it).
 * With [addTo]: add someone to that group.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun PeopleScreen(
    chat: ChatHost,
    nav: Nav,
    addTo: String?,
    lookup: ReachLookup? = chat.reachLookup,
    initialQuery: String = "",
    bridges: BridgeAccess? = chat.bridgeAccess,
    /** Renders only: open a `net/…` chat as soon as its row is found. */
    autoOpen: Boolean = false,
    /** Renders only: the people search instead of `GET /users`. */
    search: (suspend (String) -> List<User>)? = null,
) {
    val store = chat.store
    // Presence changes while the list is open: a new lookup per store version redraws the rows' indicators.
    val version by store.version.collectAsState()
    val presenceOf = remember(version) { { addr: String, kind: String -> store.presenceOf(addr, kind) } }
    var query by rememberSaveable { mutableStateOf(initialQuery) }
    var people by remember { mutableStateOf<List<User>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    // Picking people, then (two or more) naming the group.
    var naming by rememberSaveable { mutableStateOf(false) }
    var title by rememberSaveable { mutableStateOf("") }
    val picked = remember { mutableStateListOf<User>() }
    val scope = rememberCoroutineScope()
    val host = chat.host ?: "the server"
    // The address the guardians were just asked about (a child's account, §6.13).
    var awaited by remember { mutableStateOf<String?>(null) }
    val existing = remember(addTo) { addTo?.let { store.entry(it)?.info?.members?.map { m -> store.canon(m.addr) }?.toSet() }.orEmpty() }
    // An address on another domain: ask the server how it can be reached (the protocol picker), for a new chat and
    // for adding someone to a group alike.
    // `net/…`: the person's own bridge for that network (§10.5), which needs no protocol picker.
    // My bridges: the hints under the field, and whether I may add people to a portal (§10.6).
    var mine by remember { mutableStateOf<List<Bridge>?>(null) }
    // A phone number (when I have a line or a phone bridge) is `tel/+…` typed the usual way.
    val tel = bridges != null && (remember(version) { store.lines.any { it.net == Phone.TEL } } || mine.orEmpty().any { it.net == Phone.TEL && !it.deleted })
    val number = if (tel) Phone.parse(query) else null
    val emergency = bridges != null && Phone.isEmergency(query.trim().let { if (it.startsWith("tel/", ignoreCase = true)) it.drop(4) else it })
    val asked = if (number != null) "${Phone.TEL}/$number" else query
    val bridged = if (bridges != null && !emergency) Bridges.parseBridged(asked) else null
    val target = if (emergency) null else Bridges.bridgedTarget(asked)
    val remote = if (lookup != null && bridged == null) otherDomain(query, chat.host) else null
    var attempt by remember { mutableStateOf(0) }
    LaunchedEffect(bridges) {
        mine = try {
            bridges?.bridges()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            null
        }
    }
    val picker = remember(bridges) { bridges?.let { BridgedPicker(it) { id -> nav.openChat(id) } } }
    LaunchedEffect(target, picker?.attempt) {
        if (target != null && picker != null && addTo == null) {
            picker.lookUp(target)
            if (autoOpen) picker.open(target)
        }
    }
    val focus = remember { androidx.compose.ui.focus.FocusRequester() }
    // Adding someone to a portal: only its owner, only when their bridge relays household members (§10.6).
    val portal = addTo?.let { store.entry(it) }?.info?.takeIf { it.bridges.isNotEmpty() }
    val portalLabel = portal?.bridges?.firstOrNull()?.net?.let { Networks.label(it) }.orEmpty()
    val portalAdd = portal?.let { p -> mine?.let { Bridges.portalAdd(p, store.me?.addr, it, store::same) } }
    var confirmAdd by remember { mutableStateOf<User?>(null) }

    LaunchedEffect(query) {
        delay(if (query.isEmpty()) 0 else 300)
        val find: suspend (String) -> List<User> = search ?: (chat.session?.api ?: return@LaunchedEffect)::users
        try {
            // People and bots only: never a bridge's own user or a bridged person, whatever the server sends.
            people = find(query.trim()).filter { !store.isMe(it.addr) && Bridges.inPeopleLists(it.addr, it.kind) }
            error = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.userMessage(host)
        }
    }

    fun start(members: List<String>, group: Boolean) {
        val cs = chat.session ?: return
        busy = true
        scope.launch {
            try {
                val e = cs.createConversation(if (group) "group" else "direct", members, title.takeIf { group && it.isNotBlank() })
                if (e != null) nav.openChat(e.id)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = e.userMessage(host)
            } finally {
                busy = false
            }
        }
    }

    fun add(addr: String) {
        val cs = chat.session ?: return
        val conv = addTo ?: return
        busy = true
        scope.launch {
            try {
                cs.addMember(conv, addr)
                nav.pop()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = e.userMessage(host)
            } finally {
                busy = false
            }
        }
    }

    fun next() {
        when {
            picked.size == 1 -> start(listOf(picked[0].addr), group = false)
            picked.size > 1 -> naming = true
        }
    }

    if (naming && addTo == null) {
        GroupStep(picked, title, { title = it }, busy, error, onBack = { naming = false }, onCreate = { start(picked.map { it.addr }, group = true) })
        return
    }

    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.TopCenter) {
        Column(modifier = Modifier.widthIn(max = 720.dp).fillMaxSize()) {
            NAppBar(
                if (addTo != null) "Add someone" else "New chat", onBack = { nav.pop() },
                subtitle = if (picked.isNotEmpty() && addTo == null && remote == null) { { NText("${picked.size} selected", style = Nilaya.type.body, color = Nilaya.colors.muted) } } else null,
            )
            if (bridged != null) {
                NSearchField(query, "Name or address", Modifier.padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 12.dp), onValueChange = { query = it }, outlined = true, focusRequester = focus)
                val label = Networks.label(bridged.net)
                when {
                    addTo != null -> NBanner(
                        "People on $label can’t be added to a group here. Start a chat with them from New chat instead.",
                        modifier = Modifier.padding(horizontal = 16.dp),
                    )
                    target == null -> {
                        val hints = Bridges.hintsFor(query, mine.orEmpty())
                        BridgeHints(hints, none = hints.isEmpty() && mine != null, onPick = { query = it.prefix; runCatching { focus.requestFocus() } }, onSettings = { nav.push(Route.Bridges) })
                        if (hints.isNotEmpty()) NMeta("Type who or what to open after the “/”: ${hints[0].example}.", modifier = Modifier.padding(horizontal = 16.dp))
                    }
                    picker != null -> BridgedPick(
                        target, picker.state,
                        onOpen = { scope.launch { picker.open(target) } },
                        onRetryLookup = { picker.retryLookup() },
                        onSettings = { nav.push(Route.Bridges) },
                        note = if (picked.isNotEmpty()) "This opens a chat of its own: people from $label can’t join a group with others here." else null,
                    )
                }
                return@Column
            }
            if (remote != null) {
                NSearchField(query, "Name or address", Modifier.padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 12.dp), onValueChange = { query = it }, outlined = true)
                val state = rememberReach(lookup!!, query.trim(), attempt)
                val approval = (state as? PickerState.Found)?.reach?.approval
                if (approval != null) {
                    error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
                    val addr = query.trim()
                    AskGuardians(store.myChild, addr, approval, busy, asked = awaited == addr) {
                        val cs = chat.session ?: return@AskGuardians
                        busy = true
                        scope.launch {
                            try {
                                // Trying to write to them is what asks (§6.13).
                                if (addTo != null) { cs.addMember(addTo, addr); nav.pop() } else cs.createConversation("direct", listOf(addr), null)?.let { nav.openChat(it.id) }
                            } catch (e: CancellationException) {
                                throw e
                            } catch (e: Exception) {
                                if ((e as? HfcpException)?.code == "approval.needed") awaited = addr else error = e.userMessage(host)
                                cs.loadChildren(new = false)
                            } finally {
                                busy = false
                            }
                        }
                    }
                    return@Column
                }
                ProtocolPicker(
                    state, modifier = Modifier.weight(1f),
                    onStart = { protocol ->
                        // The chosen network's address (§3.2): plain for HFCP, xmpp:… for XMPP. Matrix isn't offered yet.
                        if (protocol == ChatProtocol.Matrix) com.amolven.nilaya.ui.NNotices.show("Chats over Matrix aren't available yet.")
                        else ServerReach.addressFor(query.trim(), protocol).let { addr -> if (addTo != null) add(addr) else start(listOf(addr), group = false) }
                    },
                    onRetry = { attempt++ },
                    adding = addTo != null,
                )
                return@Column
            }
            // The "To" row (§4.3 nc-pick): the picked people as chips, then the search.
            if (addTo == null && picked.isNotEmpty()) {
                FlowRow(
                    modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    picked.forEach { u -> PersonChip(u) { picked.remove(u) } }
                }
            }
            NSearchField(
                query, if (addTo != null) "Find people on this server" else if (tel) "Name, address or phone number" else "Name, address or network/…",
                Modifier.padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 8.dp), onValueChange = { query = it }, focusRequester = focus,
            )
            error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }
            if (emergency) {
                NBanner(Phone.EMERGENCY_TEXT, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger)
                return@Column
            }
            when (portalAdd) {
                PortalAdd.NotOwner -> NBanner("Only the person who owns this $portalLabel chat can add people to it.", modifier = Modifier.padding(horizontal = 16.dp))
                PortalAdd.NoRelay -> NBanner(
                    "Your $portalLabel bridge doesn’t carry other people’s messages, so only you can be in this chat.",
                    modifier = Modifier.padding(horizontal = 16.dp),
                )
                else -> Unit
            }
            // The networks I can reach through my own bridges: tapping one types `net/`.
            if (addTo == null && picked.isEmpty() && bridges != null) {
                BridgeHints(
                    Bridges.hintsFor(query, mine.orEmpty()), none = query.isBlank() && mine?.isEmpty() == true,
                    onPick = { query = it.prefix; runCatching { focus.requestFocus() } }, onSettings = { nav.push(Route.Bridges) },
                )
            }
            val list = people
            Box(modifier = Modifier.weight(1f)) {
                when {
                    list == null && error != null -> Unit // The banner above says why.
                    list == null -> NMeta("Loading people…", modifier = Modifier.padding(16.dp))
                    list.isEmpty() -> NMeta(if (query.isBlank()) "Nobody else is on this server yet." else "No one matches.", modifier = Modifier.padding(16.dp))
                    else -> LazyColumn(contentPadding = androidx.compose.foundation.layout.PaddingValues(bottom = 96.dp)) {
                        val (local, others) = list.partition { '@' !in it.addr || it.addr.substringAfter('@').equals(chat.host, ignoreCase = true) }
                        if (local.isNotEmpty()) item(key = "h-local") { SectionHeader("On $host") }
                        val blocked = portal != null && portalAdd != PortalAdd.Ok
                        val pick: (String) -> Unit = { addr -> if (portal != null) confirmAdd = list.firstOrNull { it.addr == addr } else add(addr) }
                        items(local, key = { it.addr }) { u -> PersonRow(u, store.canon(u.addr) in existing, addTo, picked, busy || blocked, pick, presenceOf(u.addr, u.kind)) }
                        if (others.isNotEmpty()) item(key = "h-other") { SectionHeader("On other servers") }
                        items(others, key = { it.addr }) { u -> PersonRow(u, store.canon(u.addr) in existing, addTo, picked, busy || blocked, pick, presenceOf(u.addr, u.kind)) }
                    }
                }
                if (addTo == null && picked.isNotEmpty()) {
                    NFab(NIcons.ChevRight, "Next", onClick = ::next, text = if (busy) "Starting…" else "Next", modifier = Modifier.align(Alignment.BottomEnd).padding(16.dp))
                }
            }
        }
    }
    // Apps MUST warn before adding someone to a portal (§10.6).
    confirmAdd?.let { u ->
        val name = u.displayName.ifBlank { u.addr }
        com.amolven.nilaya.ui.NDialog(onDismiss = { confirmAdd = null }, title = "Add $name to this $portalLabel chat?") {
            NMeta(Bridges.relayWarning(portalLabel) + " Nothing said before they join is sent.")
            com.amolven.nilaya.ui.NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirmAdd = null }, style = com.amolven.nilaya.ui.NButtonStyle.Text)
                NButton("Add", onClick = { confirmAdd = null; add(u.addr) })
            }
        }
    }
}

/** One person (§4.3): a 40 dp avatar, the name and address, and a checkbox (or, adding to a group, a tap to add). */
@Composable
private fun PersonRow(
    u: User, member: Boolean, addTo: String?, picked: MutableList<User>, busy: Boolean, add: (String) -> Unit,
    presence: com.amolven.homewren.core.state.PresenceState? = null,
) {
    val isPicked = picked.any { it.addr == u.addr }
    NListRow(
        title = u.displayName.ifBlank { u.addr },
        meta = if (member) "${u.addr} · already a member" else u.addr,
        leading = { PersonAvatar(u.displayName.ifBlank { u.addr }, u.avatarUrl, u.avatar, size = 40.dp, key = u.addr, presence = presence) },
        trailing = if (addTo == null) { { NCheckbox(isPicked) } } else null,
        enabled = !member,
        onClick = when {
            busy || member -> null
            addTo != null -> { { add(u.addr) } }
            else -> { { if (isPicked) picked.removeAll { it.addr == u.addr } else picked.add(u) } }
        },
    )
}

/** A picked person in the "To" row: 32 dp, accent container, a 24 dp avatar, the name and a remove button. */
@Composable
private fun PersonChip(u: User, onRemove: () -> Unit) {
    val c = Nilaya.colors
    val name = u.displayName.ifBlank { u.addr }
    Row(
        modifier = Modifier.height(32.dp).clip(RoundedCornerShape(8.dp)).background(c.accentSoft).padding(start = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        PersonAvatar(name, u.avatarUrl, u.avatar, size = 24.dp, key = u.addr)
        NText(name, style = Nilaya.type.button, color = c.onAccentSoft, maxLines = 1)
        Box(
            modifier = Modifier.size(32.dp).clip(CircleShape).clickable(role = Role.Button, onClickLabel = "Remove $name", onClick = onRemove),
            contentAlignment = Alignment.Center,
        ) { NIcon(NIcons.Close, tint = c.onAccentSoft, size = 18.dp, description = "Remove $name") }
    }
}

/** Naming the group (§4.3 nc-group): a photo button beside the name, the lock it will get, its members, Create. */
@Composable
private fun GroupStep(members: List<User>, title: String, onTitle: (String) -> Unit, busy: Boolean, error: String?, onBack: () -> Unit, onCreate: () -> Unit) {
    Column(modifier = Modifier.fillMaxSize()) {
        NAppBar("Name the group", onBack = onBack)
        Column(
            modifier = Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Row(verticalAlignment = Alignment.Bottom, horizontalArrangement = Arrangement.spacedBy(16.dp)) {
                Box(
                    modifier = Modifier.size(72.dp).clip(RoundedCornerShape(22.dp)).background(Nilaya.colors.accentSoft),
                    contentAlignment = Alignment.Center,
                ) { NIcon(NIcons.People, tint = Nilaya.colors.onAccentSoft, size = 30.dp) }
                NTextField(title, onTitle, label = "Group name", modifier = Modifier.weight(1f), placeholder = "Optional")
            }
            error?.let { NBanner(it, tone = NTone.Danger) }
            NSectionLabel("${members.size + 1} members")
            members.forEach { u ->
                NListRow(
                    title = u.displayName.ifBlank { u.addr }, meta = u.addr,
                    leading = { PersonAvatar(u.displayName.ifBlank { u.addr }, u.avatarUrl, u.avatar, size = 40.dp, key = u.addr) },
                )
            }
        }
        NButton(
            if (busy) "Creating…" else "Create group", onClick = onCreate, enabled = !busy,
            modifier = Modifier.fillMaxWidth().padding(16.dp),
        )
    }
}
