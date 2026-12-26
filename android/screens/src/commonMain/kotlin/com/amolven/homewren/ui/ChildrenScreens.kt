// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.AdminUser
import com.amolven.homewren.core.api.Approval
import com.amolven.homewren.core.api.Child
import com.amolven.homewren.core.api.ChildPerson
import com.amolven.homewren.core.api.Children
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.QuietSpan
import com.amolven.homewren.core.api.QuietTimes
import com.amolven.homewren.core.api.Reaching
import com.amolven.homewren.core.api.SendTimes
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.sync.ChatSession
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.core.text.now
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCard
import com.amolven.nilaya.ui.NChevron
import com.amolven.nilaya.ui.NChip
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NRadio
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NSwitchRow
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.datetime.TimeZone
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Children's accounts (spec §6.13). For guardians: who waits for a yes, and each child's stage, rules, quiet hours and
// people. For the child: the same rules in plain words, with who set them. The server enforces all of it; these
// screens only show and change it.

private val side = Modifier.padding(horizontal = 16.dp)

/** Runs changes to children's accounts, one at a time, and says what went wrong. */
class ChildActions(private val session: ChatSession?, private val host: String, private val scope: kotlinx.coroutines.CoroutineScope) {
    var busy by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
        private set

    fun run(done: () -> Unit = {}, change: suspend HfcpApi.() -> Unit) {
        if (busy) return
        busy = true
        scope.launch {
            try {
                guarded(host, { error = it }) {
                    session?.changeChildren(change)
                    done()
                }
            } finally {
                busy = false
            }
        }
    }
}

@Composable
fun rememberChildActions(session: ChatSession?, host: String): ChildActions {
    val scope = rememberCoroutineScope()
    return remember(session, host) { ChildActions(session, host, scope) }
}

@Composable
private fun ErrorLine(actions: ChildActions) {
    actions.error?.let { NBanner(it, modifier = side, tone = NTone.Danger) }
}

@Composable
private fun Section(title: String) = NSectionLabel(title, Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp, bottom = 4.dp))

// ---------------------------------------------------------------- approvals

/** Everyone who waits for my yes. */
@Composable
fun ApprovalsPage(list: List<Approval>, actions: ChildActions) {
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        ErrorLine(actions)
        NMeta("A child hears from someone new only after you approve. You see who it is, not what they wrote.", modifier = side)
        if (list.isEmpty()) NMeta("Nothing is waiting.", modifier = Modifier.padding(16.dp))
        Approvals(list, actions)
    }
}

@Composable
private fun Approvals(list: List<Approval>, actions: ChildActions) {
    list.forEach { a ->
        key(a.key) {
            NCard(modifier = side.fillMaxWidth()) {
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    val first = a.people.firstOrNull()
                    PersonAvatar(first?.name ?: a.title ?: "?", null, null, size = 40.dp, key = first?.addr ?: a.conv.orEmpty(), group = first == null)
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        NText(Children.approvalText(a), style = Nilaya.type.bodyLargeStrong)
                        a.people.forEach { NMeta(Children.whereabouts(it), maxLines = 2) }
                    }
                }
                NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                    if (!a.trust) NButton("Block", onClick = { actions.run { decide(a, "block") } }, style = NButtonStyle.Text, enabled = !actions.busy)
                    NButton("Not now", onClick = { actions.run { decide(a, "later") } }, style = NButtonStyle.Secondary, enabled = !actions.busy)
                    NButton("Approve", onClick = { actions.run { decide(a, "approve") } }, enabled = !actions.busy)
                }
            }
        }
    }
}

// ---------------------------------------------------------------- a guardian's page

/** The children I look after, one at a time. [find] looks up this server's people. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ChildrenPage(children: List<Child>, approvals: List<Approval>, actions: ChildActions, find: suspend (String) -> List<User> = { emptyList() }, start: String? = null) {
    var addr by remember { mutableStateOf(start) }
    val child = children.firstOrNull { it.addr == addr } ?: children.firstOrNull()
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        ErrorLine(actions)
        if (child == null) {
            NMeta("No child's account. An admin makes one under Accounts.", modifier = Modifier.padding(16.dp))
            return@Column
        }
        if (children.size > 1) FlowRow(modifier = side, horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            children.forEach { c -> NChip(c.name, selected = c.addr == child.addr, onClick = { addr = c.addr }) }
        }
        key(child.addr) { ChildSettings(child, approvals.filter { it.child.addr == child.addr }, actions, find) }
    }
}

private fun ChildActions.patch(c: Child, done: () -> Unit = {}, fields: JsonObjectBuilder.() -> Unit) {
    val changes: JsonObject = buildJsonObject(fields)
    run(done) { updateChild(c.addr, changes) }
}

@Composable
private fun ChildSettings(c: Child, waiting: List<Approval>, actions: ChildActions, find: suspend (String) -> List<User>) {
    val name = c.name
    val on = !actions.busy
    var ending by remember { mutableStateOf(false) }
    if (waiting.isNotEmpty()) {
        Section("Waiting for you")
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) { Approvals(waiting, actions) }
    }
    Section("Who $name can talk to")
    Column(modifier = side, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Children.stages.forEach { s -> OptionCard(s.name, s.text, selected = c.stage == s.id, enabled = on) { if (c.stage != s.id) actions.patch(c) { put("stage", s.id) } } }
    }
    if (c.stage != Children.NEAR_ADULT) {
        NSwitchRow("People from groups you approved", c.rules.groupPeople, { v -> actions.patch(c) { put("group_people", v) } }, modifier = Modifier.padding(top = 8.dp), meta = "They can write, and new people in those groups are fine", enabled = on)
        NSwitchRow("Everyone on paired servers", c.rules.paired, { v -> actions.patch(c) { put("paired", v) } }, meta = "Servers your admin paired with this one", enabled = on)
    }
    NSwitchRow("Bots and other networks", c.rules.links, { v -> actions.patch(c) { put("links", v) } }, meta = "Let $name connect Matrix and others. New people there still follow the rules above", enabled = on)
    ChoiceRow("Calls", "Guardians and the trusted adult can always call", Children.scopes, c.rules.calls, enabled = on) { v -> actions.patch(c) { put("calls", v) } }
    ChoiceRow("Attachments", "Photos, voice messages and files, sent and opened. Guardians and the trusted adult always can", Children.scopes, c.rules.files, enabled = on) { v ->
        actions.patch(c) { put("files", v) }
    }
    Section("Quiet hours")
    QuietHours(c, actions)
    Section("People")
    People(c, actions, find)
    Section("What $name sees")
    NMeta(
        "$name reads these rules under Your rules, with who set them and every change below. You decide who, not what: nobody is shown $name's messages here. " +
            "The server's admin can read everything on it, like everyone else's.",
        modifier = side,
    )
    Log(c)
    NDivider(Modifier.padding(horizontal = 16.dp, vertical = 16.dp))
    NButton("End the child's account", onClick = { ending = true }, style = NButtonStyle.Secondary, enabled = on, modifier = side)
    if (ending) ConfirmDialog(
        "End $name's child's account?", "It becomes an ordinary account: no approvals and no quiet hours. Who you approved or blocked is forgotten.", "End it",
        onDismiss = { ending = false }, danger = true,
    ) { actions.run { unmarkChild(c.addr) } }
}

/** A choice with a line under it. */
@Composable
internal fun OptionCard(title: String, text: String?, selected: Boolean, enabled: Boolean = true, onClick: () -> Unit) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(12.dp)
    Row(
        modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 48.dp).clip(shape).background(if (selected) c.accentSoft else c.surface)
            .border(1.dp, if (selected) c.accent else c.border, shape)
            .selectable(selected, enabled = enabled, role = Role.RadioButton, onClick = onClick).padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        NRadio(selected)
        Column(modifier = Modifier.weight(1f)) {
            NText(title, style = Nilaya.type.bodyStrong, color = if (selected) c.onAccentSoft else c.fg)
            if (text != null) NMeta(text, color = if (selected) c.onAccentSoft else c.muted)
        }
    }
}

/** A setting with a few values: the row says the one it has, a tap offers the others. */
@Composable
internal fun <T> ChoiceRow(title: String, about: String?, options: List<Pair<T, String>>, value: T, enabled: Boolean = true, onChange: (T) -> Unit) {
    var open by remember { mutableStateOf(false) }
    NListRow(title, meta = options.firstOrNull { it.first == value }?.second, trailing = { NChevron() }, onClick = { open = true }, enabled = enabled)
    if (open) NDialog(onDismiss = { open = false }, title = title) {
        if (about != null) NMeta(about)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            options.forEach { (v, label) ->
                OptionCard(label, null, selected = v == value) {
                    open = false
                    if (v != value) onChange(v)
                }
            }
        }
    }
}

// ---------------------------------------------------------------- quiet hours

@Composable
private fun QuietLines(q: QuietTimes, use24: Boolean) {
    NText(Children.span(q.span, use24), style = Nilaya.type.bodyLargeStrong)
    q.weekend?.let { NText("Friday and Saturday ${Children.span(it, use24)}", style = Nilaya.type.body) }
}

@Composable
private fun QuietHours(c: Child, actions: ChildActions) {
    val use24 = use24Hour()
    val h = c.quiet.hours
    val q = c.quiet
    val on = !actions.busy
    var editing by remember { mutableStateOf(false) }
    NCard(modifier = side.fillMaxWidth()) {
        if (h != null) QuietLines(h, use24) else NText("No quiet hours", style = Nilaya.type.bodyLargeStrong)
        NMeta(
            when {
                h == null -> "Set times when ${c.name} can't send and nothing rings."
                q.offUntil != null -> "Lifted until ${Children.clock(q.offUntil, q.timeZone, use24)}"
                q.now -> "Quiet now, until ${Children.clock(q.until, q.timeZone, use24)}"
                else -> "${c.name} can't send, and nothing rings. Messages wait."
            },
            modifier = Modifier.padding(top = 2.dp),
        )
        NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
            if (h != null) NButton(
                if (q.offUntil != null) "Put them back" else "Lift for tonight", onClick = { actions.patch(c) { put("stay_up", q.offUntil == null) } }, style = NButtonStyle.Secondary, enabled = on,
            )
            NButton(if (h != null) "Change" else "Set", onClick = { editing = true }, style = NButtonStyle.Secondary, enabled = on)
        }
        if (h != null) NMeta(
            "Always reachable: ${Children.alwaysReachable(c).joinToString(", ") { it.name }}. This server can't call emergency numbers: use a phone.",
            modifier = Modifier.padding(top = 12.dp),
        )
    }
    if (editing) QuietDialog(h, use24, actions, onDismiss = { editing = false }) { times ->
        actions.patch(c, done = { editing = false }) {
            put("quiet", times?.json() ?: JsonNull)
            put("time_zone", TimeZone.currentSystemDefault().id)
        }
    }
}

/** The times, every night and if wanted others for Friday and Saturday nights; null turns them off. */
@Composable
private fun QuietDialog(now: QuietTimes?, use24: Boolean, actions: ChildActions, onDismiss: () -> Unit, onSave: (QuietTimes?) -> Unit) {
    fun shown(t: String) = SendTimes.parseClock(t)?.let { SendTimes.clockText(it, use24) } ?: t
    val at = remember { now ?: QuietTimes("21:00", "07:00") }
    val from = remember { mutableStateOf(shown(at.from)) }
    val to = remember { mutableStateOf(shown(at.to)) }
    var weekend by remember { mutableStateOf(at.weekend != null) }
    val wFrom = remember { mutableStateOf(shown(at.weekend?.from ?: "22:00")) }
    val wTo = remember { mutableStateOf(shown(at.weekend?.to ?: "08:00")) }
    fun read(a: androidx.compose.runtime.State<String>) = SendTimes.parseClock(a.value)?.let { SendTimes.clockText(it, use24 = true) }
    val span = read(from)?.let { f -> read(to)?.let { QuietSpan(f, it) } }
    val wSpan = read(wFrom)?.let { f -> read(wTo)?.let { QuietSpan(f, it) } }
    NDialog(onDismiss = onDismiss, title = "Quiet hours") {
        actions.error?.let { NMeta(it, color = Nilaya.colors.danger) }
        TimeSpan("Every night", from, to)
        CheckRow("Other times on Friday and Saturday nights", weekend) { weekend = it }
        if (weekend) TimeSpan("Friday and Saturday", wFrom, wTo)
        if (span == null || (weekend && wSpan == null)) NMeta(if (use24) "Write times like 21:00." else "Write times like 9:00 PM.", color = Nilaya.colors.danger)
        NButtonRow(modifier = Modifier.padding(top = 4.dp)) {
            if (now != null) NButton("Turn off", onClick = { onSave(null) }, style = NButtonStyle.Text, enabled = !actions.busy)
            NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
            NButton("Save", enabled = !actions.busy && span != null && (!weekend || wSpan != null), onClick = { onSave(QuietTimes(span!!.from, span.to, wSpan.takeIf { weekend })) })
        }
    }
}

@Composable
private fun TimeSpan(label: String, from: androidx.compose.runtime.MutableState<String>, to: androidx.compose.runtime.MutableState<String>) {
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        NText(label, style = Nilaya.type.section)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            NTextField(from.value, { from.value = it }, label = null, modifier = Modifier.weight(1f))
            NMeta("to")
            NTextField(to.value, { to.value = it }, label = null, modifier = Modifier.weight(1f))
        }
    }
}

// ---------------------------------------------------------------- people

@Composable
private fun People(c: Child, actions: ChildActions, find: suspend (String) -> List<User>) {
    val on = !actions.busy
    val known = c.people.filter { it.state != "asked" }
    var changing by remember { mutableStateOf<ChildPerson?>(null) }
    var removing by remember { mutableStateOf<ChildPerson?>(null) }
    var adding by remember { mutableStateOf<Boolean?>(null) } // true: a trusted adult
    if (known.isEmpty()) NMeta("Nobody from outside yet. Everyone on this server can always talk to ${c.name}.", modifier = side)
    known.forEach { p ->
        NListRow(
            p.name,
            meta = if (p.contact.home) "On this server" else (if (p.displayName.isNotBlank()) Reaching.displayAddr(p.addr) + " · " else "") + Networks.label(p.network ?: "hfcp"),
            leading = { PersonAvatar(p.name, null, null, size = 40.dp, key = p.addr) },
            trailing = { NTag(if (p.trusted) "Trusted adult" else stateName(p)) },
            onClick = { if (p.trusted) removing = p else changing = p }, enabled = on,
        )
    }
    NListRow("Add someone", icon = NIcons.PersonAdd, onClick = { adding = false }, enabled = on)
    if (c.trusted.size < 2) NListRow("Add a trusted adult", meta = "Someone ${c.name} can turn to without you", icon = NIcons.Shield, onClick = { adding = true }, enabled = on)

    changing?.let { p ->
        NDialog(onDismiss = { changing = null }, title = "${p.name} and ${c.name}") {
            fun set(state: String, always: Boolean?) {
                changing = null
                actions.run { setChildPerson(c.addr, p.addr, state, always) }
            }
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                val home = p.contact.home
                val plain = p.state == "approved" && !p.always
                if (p.state == "later") OptionCard("Not now", null, selected = true) { changing = null }
                if (!home) OptionCard("Approved", "They can write to ${c.name}, except in quiet hours", selected = plain) { if (plain) changing = null else set("approved", false) }
                OptionCard("Always reachable", "Quiet hours don't stop them", selected = p.always && p.state == "approved") { if (p.always && p.state == "approved") changing = null else set("approved", true) }
                if (!home) OptionCard("Blocked", "No messages or calls", selected = p.state == "blocked") { if (p.state == "blocked") changing = null else set("blocked", null) }
                NButton("Remove from list", onClick = { changing = null; actions.run { forgetChildPerson(c.addr, p.addr) } }, style = NButtonStyle.Text)
            }
        }
    }
    removing?.let { p ->
        ConfirmDialog(
            "Remove ${p.name} as ${c.name}'s trusted adult?",
            (if (p.contact.home) "Quiet hours apply to ${p.name} again." else "${p.name} is blocked at once: no messages or calls.") +
                " ${c.name} is told that you did this and when, and can ask for someone else.",
            "Remove", onDismiss = { removing = null }, danger = true,
        ) { actions.run { removeTrusted(c.addr, p.addr) } }
    }
    adding?.let { trusted -> AddPerson(c, trusted, actions, find) { adding = null } }
}

private fun stateName(p: ChildPerson): String = when (p.state) {
    "approved" -> if (p.always) "Always" else "Approved"
    "later" -> "Not now"
    else -> "Blocked"
}

@Composable
private fun AddPerson(c: Child, trusted: Boolean, actions: ChildActions, find: suspend (String) -> List<User>, onDone: () -> Unit) {
    var addr by remember { mutableStateOf("") }
    var home by remember { mutableStateOf<List<User>>(emptyList()) }
    LaunchedEffect(Unit) {
        home = try {
            find("").filter { it.kind == "person" && it.addr != c.addr }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            emptyList() // Typing an address still works.
        }
    }
    val at = addr.trim().lowercase()
    val local = home.any { it.addr == at }
    NDialog(onDismiss = onDone, title = if (trusted) "Trusted adult" else "Who may talk to ${c.name}") {
        actions.error?.let { NMeta(it, color = Nilaya.colors.danger) }
        AddressField(addr, { addr = it }, label = if (trusted) "A grandparent, a teacher, an aunt" else "Address")
        home.filter { at.isNotEmpty() && !local && (it.addr.startsWith(at) || it.displayName.startsWith(at, ignoreCase = true)) }.take(3).forEach { u ->
            NListRow(u.displayName.ifBlank { u.addr }, meta = u.addr, onClick = { addr = u.addr })
        }
        NMeta(
            if (trusted) "${c.name} can always reach them, also in quiet hours. Stages and blocks don't touch them. You can remove them any time, and ${c.name} is told if you do. " +
                "Their messages are stored here like all others, so the admin could read them."
            else "Someone at home is added to those quiet hours never stop.",
        )
        NButtonRow(modifier = Modifier.padding(top = 4.dp)) {
            NButton("Cancel", onClick = onDone, style = NButtonStyle.Text)
            NButton(if (trusted) "Add trusted adult" else "Approve", enabled = !actions.busy && at.isNotEmpty(), onClick = {
                actions.run(onDone) { setChildPerson(c.addr, at, "approved", always = true.takeIf { local || trusted }, trusted = trusted) }
            })
        }
    }
}

@Composable
private fun AddressField(value: String, onChange: (String) -> Unit, label: String) =
    NTextField(value, onChange, label = label, placeholder = "name@their-server.example", keyboardType = KeyboardType.Email)

/** Who changed what and when, the newest first. */
@Composable
private fun Log(c: Child) {
    var all by remember { mutableStateOf(false) }
    val use24 = use24Hour()
    val zone = remember { TimeZone.currentSystemDefault() }
    Column(modifier = side.padding(top = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        (if (all) c.log else c.log.take(4)).forEach { l ->
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                NMeta(Times.parse(l.at)?.let { Times.listTime(it, now(), zone, use24 = use24) }.orEmpty(), modifier = Modifier.width(76.dp), maxLines = 1)
                NText("${l.by?.name ?: "Someone"} ${Children.logText(l, use24)}", modifier = Modifier.weight(1f))
            }
        }
    }
    if (c.log.size > 4) NButton(if (all) "Show less" else "Show all changes", onClick = { all = !all }, style = NButtonStyle.Text)
}

// ---------------------------------------------------------------- the child's page

/** "Your rules": what my guardians set, in plain words. */
@Composable
fun MyRulesPage(c: Child, actions: ChildActions) {
    val use24 = use24Hour()
    val g = Children.guardians(c, "and")
    val asked = c.people.filter { it.state != "approved" }
    val others = c.waiting - (asked + c.trustAsks).count { it.state == "asked" }
    var dropping by remember { mutableStateOf<ChildPerson?>(null) }
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        ErrorLine(actions)
        NMeta("$g set these for you: ${Children.stageName(c.stage)}. If something seems wrong, ask them.", modifier = side)
        Section("Who you can talk to")
        Children.ruleLines(c).forEach { line ->
            Row(modifier = side.padding(vertical = 2.dp), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                NText("•", color = Nilaya.colors.muted)
                NText(line)
            }
        }
        asked.forEach { p -> NListRow(p.name, meta = Children.answerText(c, p), leading = { PersonAvatar(p.name, null, null, size = 40.dp, key = p.addr) }) }
        if (others > 0) NMeta("${if (others == 1) "Someone new is" else "$others new people are"} waiting for ${Children.guardians(c)} to answer.", modifier = side)
        Section("Quiet hours")
        Column(modifier = side, verticalArrangement = Arrangement.spacedBy(4.dp)) {
            val h = c.quiet.hours
            if (h == null) NText("You have none.") else {
                QuietLines(h, use24)
                NMeta(
                    (c.quiet.offUntil?.let { "Lifted until ${Children.clock(it, c.quiet.timeZone, use24)}. " } ?: "") +
                        "You can't send then and nothing rings. Messages wait for you. You can always reach ${Children.list(Children.alwaysReachable(c).map { it.name }, "and")}. " +
                        "This app can't call emergency numbers: use a phone.",
                )
            }
        }
        Section("Your trusted adult")
        c.trustRemoved?.let { r ->
            val day = Times.parse(r.at)?.let { Times.day(it, now(), TimeZone.currentSystemDefault()) + ": " }.orEmpty()
            NText("$day${r.byName} removed ${r.name} as your trusted adult. You can ask for someone else.", modifier = side)
        }
        c.trusted.forEach { p ->
            NListRow(
                p.name, meta = "You can always write to or call them. If someone removes them, you see who and when",
                leading = { PersonAvatar(p.name, null, null, size = 40.dp, key = p.addr) },
                trailing = { NIconButton(NIcons.Close, "Remove ${p.name} as trusted adult", onClick = { dropping = p }, tint = Nilaya.colors.muted) },
            )
        }
        if (c.trusted.size < 2) AskTrusted(c, actions)
        Section("Who can see what")
        NMeta("$g can see who wants to talk to you, not what you write. The person who runs this server can read everything on it, yours and everyone else's.", modifier = side)
        if (c.log.isNotEmpty()) {
            Section("Changes")
            Log(c)
        }
    }
    dropping?.let { p ->
        ConfirmDialog(
            "Is ${p.name} no longer your trusted adult?", "You can still talk to them for now, but $g could then block them.", "Remove as trusted adult", onDismiss = { dropping = null },
        ) { actions.run { dropTrusted(p.addr) } }
    }
}

/** The child asks for someone they can always reach. */
@Composable
private fun AskTrusted(c: Child, actions: ChildActions) {
    val g = Children.guardians(c)
    var asking by remember { mutableStateOf(false) }
    c.trustAsks.forEach { p ->
        NMeta("You asked for ${p.name}. ${if (p.state == "asked") "Waiting for $g." else "The answer was not now. You can ask again tomorrow."}", modifier = side)
    }
    NListRow(
        "Ask for ${if (c.trustRemoved != null) "someone else" else if (c.trusted.isNotEmpty()) "a second one" else "a trusted adult"}",
        meta = "Someone you can always reach, also in quiet hours", icon = NIcons.PersonAdd, onClick = { asking = true },
    )
    if (asking) {
        var addr by remember { mutableStateOf("") }
        NDialog(onDismiss = { asking = false }, title = "Your trusted adult") {
            actions.error?.let { NMeta(it, color = Nilaya.colors.danger) }
            AddressField(addr, { addr = it }, label = "Who should you always be able to reach?")
            NButtonRow(modifier = Modifier.padding(top = 4.dp)) {
                NButton("Cancel", onClick = { asking = false }, style = NButtonStyle.Text)
                NButton("Ask $g", enabled = !actions.busy && addr.isNotBlank(), onClick = { actions.run({ asking = false }) { askTrusted(addr.trim()) } })
            }
        }
    }
}

/** In place of the message box, in quiet hours. */
@Composable
fun QuietBar(c: Child, modifier: Modifier = Modifier) {
    Column(modifier = Modifier.fillMaxWidth()) {
        NDivider()
        Column(modifier = modifier.padding(horizontal = 16.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            NText("Quiet hours until ${Children.clock(c.quiet.until, c.quiet.timeZone, use24Hour())}", style = Nilaya.type.bodyStrong)
            NMeta("You can always write to ${Children.list(Children.alwaysReachable(c).map { it.name }, "and")}.")
        }
    }
}

/** New chat, on a child's account: the guardians have to say yes to [addr] first (`approval.needed`). */
@Composable
fun AskGuardians(c: Child?, addr: String, why: String?, busy: Boolean, asked: Boolean, onAsk: () -> Unit) {
    val g = c?.let { Children.guardians(it) } ?: "your guardians"
    val known = c?.people?.firstOrNull { Reaching.displayAddr(it.addr) == Reaching.displayAddr(addr.lowercase()) }
    val waiting = asked || known?.state == "asked"
    NCard(modifier = side.fillMaxWidth()) {
        NText(Reaching.displayAddr(addr), style = Nilaya.type.bodyLargeStrong)
        NMeta(
            if (waiting) "$g has been asked. You can start the chat once they say yes." else why ?: "$g has to say yes first.",
            modifier = Modifier.padding(top = 2.dp),
        )
        if (!waiting && known == null) NButton("Ask $g", onClick = onAsk, enabled = !busy, modifier = Modifier.padding(top = 12.dp))
    }
}

// ---------------------------------------------------------------- for admins

/** Makes [u] a child's account, or changes its stage and guardians. */
@Composable
fun MarkChildDialog(u: AdminUser, users: List<AdminUser>, children: List<Child>, me: String?, actions: ChildActions, onDone: () -> Unit) {
    val now = children.firstOrNull { it.addr == u.addr }
    val adults = users.filter { x -> x.kind == "person" && !x.disabled && x.addr != u.addr && children.none { it.addr == x.addr } }
    var stage by remember { mutableStateOf(now?.stage ?: "approved") }
    var picked by remember { mutableStateOf(now?.guardians?.map { it.addr } ?: listOfNotNull(me)) }
    NDialog(onDismiss = onDone, title = "${u.displayName.ifBlank { u.addr }}'s account") {
        actions.error?.let { NMeta(it, color = Nilaya.colors.danger) }
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            NText("Stage", style = Nilaya.type.section)
            Children.stages.forEach { s -> OptionCard(s.name, s.text, selected = stage == s.id) { stage = s.id } }
        }
        Column {
            NText("Guardians", style = Nilaya.type.section)
            adults.forEach { a -> CheckRow(a.displayName.ifBlank { a.addr }, a.addr in picked) { on -> picked = if (on) picked + a.addr else picked - a.addr } }
        }
        if (now == null) NMeta("Chats with people from outside are hidden until a guardian approves them. While there is a child's account, nobody can sign themselves up on this server.")
        NButtonRow(modifier = Modifier.padding(top = 4.dp)) {
            NButton("Cancel", onClick = onDone, style = NButtonStyle.Text)
            NButton(if (now != null) "Save" else "Make it a child's account", enabled = !actions.busy && picked.isNotEmpty(), onClick = {
                actions.run(onDone) { markChild(u.addr, stage, picked, TimeZone.currentSystemDefault().id) }
            })
        }
    }
}
