package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.AdminUser
import com.amolven.homewren.core.api.Builtin
import com.amolven.homewren.core.api.BuiltinAdmin
import com.amolven.homewren.core.api.BuiltinMode
import com.amolven.homewren.core.api.BuiltinTone
import com.amolven.homewren.core.api.Networks
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCheckbox
import com.amolven.nilaya.ui.NChoiceCell
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya

/*
 * Admin › Bridges › Built-in bridges (spec §10.10): per network, who may set one up (off, everyone, chosen people),
 * its worker process (Restart when paused), and how far back it catches up after a gap. Words and limits are core's
 * (Builtin.kt); nothing is styled anew.
 */

/** What an admin can change on a built-in network; each call answers with the updated entry. */
class BuiltinAdminActions(
    val mode: (net: String, mode: BuiltinMode) -> Unit = { _, _ -> },
    val people: (net: String, addrs: List<String>) -> Unit = { _, _ -> },
    val catchup: (net: String, seconds: Int, events: Int) -> Unit = { _, _, _ -> },
    val restart: (net: String) -> Unit = {},
)

/** The "Built-in bridges" section: one card per network. */
@Composable
fun AdminBuiltinSection(entries: List<BuiltinAdmin>, users: List<AdminUser>, busy: String?, actions: BuiltinAdminActions) {
    if (entries.isEmpty()) return
    NSectionLabel("Built-in bridges", Modifier.padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 4.dp))
    NMeta(
        "Bridges this server runs itself. Off until you turn one on; whoever may use it sets it up in Settings › Bridges with their own account.",
        modifier = Modifier.padding(horizontal = 16.dp),
    )
    entries.forEach { e -> AdminBuiltinCard(e, users, busy = busy == e.net, actions = actions) }
}

@Composable
private fun AdminBuiltinCard(e: BuiltinAdmin, users: List<AdminUser>, busy: Boolean, actions: BuiltinAdminActions) {
    val c = Nilaya.colors
    val label = e.name.ifBlank { Networks.label(e.net) }
    val mode = BuiltinMode.of(e.mode)
    var picking by remember { mutableStateOf(false) }
    // The catch-up fields as typed, reset whenever the server's values change.
    var hours by remember(e.catchupMaxAge) { mutableStateOf(Builtin.hoursOf(e.catchupMaxAge).toString()) }
    var events by remember(e.catchupMaxEvents) { mutableStateOf(e.catchupMaxEvents.toString()) }
    val h = Builtin.parseHours(hours)
    val n = Builtin.parseEvents(events)
    val changed = h != null && n != null && (h != Builtin.hoursOf(e.catchupMaxAge) || n != e.catchupMaxEvents)
    val shape = RoundedCornerShape(16.dp)

    Column(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp).clip(shape).background(c.surface).border(1.dp, c.border, shape).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            NIcon(networkIcon(e.net) ?: NIcons.NetBridge, tint = c.fg, size = 24.dp)
            Column(Modifier.weight(1f)) {
                NText(label, style = Nilaya.type.bodyLargeStrong)
                NMeta(Builtin.countLine(e.bridges))
            }
        }
        if (e.about.isNotBlank()) NMeta(e.about)
        e.unavailable?.let { NBanner(com.amolven.homewren.core.api.Bridges.sentence(it), tone = NTone.Warning) }

        // Who may use it.
        NText("Who can set it up", style = Nilaya.type.section)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            BuiltinMode.entries.forEach { m ->
                NChoiceCell(m.label, selected = mode == m, modifier = Modifier.fillMaxWidth(), enabled = !busy) { if (m != mode) actions.mode(e.net, m) }
            }
        }
        NMeta(
            when (mode) {
                BuiltinMode.Off -> "Nobody can set it up, and bridges already set up stop. Their accounts are kept for when it is back on."
                BuiltinMode.Everyone -> "Everyone on this server can connect their own $label account."
                BuiltinMode.Chosen -> "Only the people below. Taking someone off stops their bridge; their account is kept."
            },
        )
        if (mode == BuiltinMode.Chosen) {
            Column {
                if (e.people.isEmpty()) NMeta("Nobody chosen yet.", modifier = Modifier.padding(vertical = 4.dp))
                e.people.forEach { p ->
                    Row(Modifier.fillMaxWidth().padding(vertical = 2.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        PersonAvatar(p.displayName.ifBlank { p.addr }, null, null, size = 32.dp, key = p.addr)
                        Column(Modifier.weight(1f)) {
                            NText(p.displayName.ifBlank { p.addr }, style = Nilaya.type.bodyLarge, maxLines = 1)
                            NMeta("@${p.addr}", maxLines = 1)
                        }
                        NIconButton(NIcons.Close, "Remove ${p.displayName.ifBlank { p.addr }}", onClick = {
                            actions.people(e.net, e.people.map { it.addr }.filter { it != p.addr })
                        }, tint = c.muted)
                    }
                }
                NButton("Choose people", onClick = { picking = true }, style = NButtonStyle.Text, icon = NIcons.PersonAdd, enabled = !busy)
            }
        }

        // The worker.
        NText("Worker", style = Nilaya.type.section)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            val (icon, tint) = when (Builtin.workerTone(e.worker)) {
                BuiltinTone.Good -> NIcons.CheckCircle to c.success
                BuiltinTone.Busy -> NIcons.Refresh to c.muted
                BuiltinTone.Attention -> NIcons.Timer to c.muted
                BuiltinTone.Bad -> NIcons.Alert to c.danger
            }
            NIcon(icon, tint = tint, size = 18.dp)
            NText(Builtin.workerLine(e.worker), style = Nilaya.type.body, modifier = Modifier.weight(1f))
        }
        e.worker?.note?.takeIf { it.isNotBlank() }?.let { NMeta(com.amolven.homewren.core.api.Bridges.sentence(it)) }
        e.worker?.crypto?.takeIf { it.isNotBlank() }?.let { NMeta("Encryption: $it") }
        if (Builtin.canRestart(e.worker)) {
            NButton(if (busy) "Restarting…" else "Restart", onClick = { actions.restart(e.net) }, style = NButtonStyle.Secondary, icon = NIcons.Refresh, compact = true, enabled = !busy)
        }

        // Catching up after a gap.
        NText("Catching up", style = Nilaya.type.section)
        InlineNumber(
            before = "Catch up missed messages up to", value = hours, onChange = { hours = it.filter(Char::isDigit).take(4) }, after = "hours back",
            error = if (h == null) "0 to ${Builtin.MAX_HOURS} hours (30 days)" else null, enabled = !busy,
        )
        InlineNumber(
            before = "And at most", value = events, onChange = { events = it.filter(Char::isDigit).take(5) }, after = "messages per chat",
            error = if (n == null) "0 to ${"%,d".format(Builtin.MAX_EVENTS)} messages" else null, enabled = !busy,
        )
        NMeta(if (h == 0 || n == 0) "0 turns catching up off: after a gap, chats only say that messages were missed." else "0 turns catching up off.")
        if (changed) {
            NButtonRow {
                NButton("Reset", onClick = { hours = Builtin.hoursOf(e.catchupMaxAge).toString(); events = e.catchupMaxEvents.toString() }, style = NButtonStyle.Text, compact = true)
                NButton("Save", onClick = { actions.catchup(e.net, Builtin.secondsOf(h!!), n!!) }, compact = true, enabled = !busy)
            }
        }
    }

    if (picking) PeoplePicker(label, users, e.people.map { it.addr }.toSet(), onDismiss = { picking = false }) { addrs ->
        picking = false
        actions.people(e.net, addrs)
    }
}

/** "Catch up missed messages up to / [72] hours back": the sentence, then the number in a small field before its unit. */
@Composable
private fun InlineNumber(before: String, value: String, onChange: (String) -> Unit, after: String, error: String?, enabled: Boolean) {
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        NText(before, style = Nilaya.type.body)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            NTextField(value, onChange, label = null, keyboardType = KeyboardType.Number, modifier = Modifier.width(112.dp), enabled = enabled)
            NText(after, style = Nilaya.type.body, modifier = Modifier.weight(1f))
        }
        error?.let { NMeta(it, color = Nilaya.colors.danger) }
    }
}

/** Chooses people on this server (not bots or bridges' accounts) from the admin's list of accounts. */
@Composable
private fun PeoplePicker(label: String, users: List<AdminUser>, chosen: Set<String>, onDismiss: () -> Unit, onDone: (List<String>) -> Unit) {
    var picked by remember { mutableStateOf(chosen) }
    val people = Builtin.choosable(users)
    NDialog(onDismiss = onDismiss, title = "Who can use $label") {
        if (people.isEmpty()) NMeta("No people on this server yet.")
        Column {
            people.forEach { u ->
                val on = u.addr in picked
                Row(
                    modifier = Modifier.fillMaxWidth().clickable(role = Role.Checkbox) { picked = if (on) picked - u.addr else picked + u.addr }.padding(vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    NCheckbox(on)
                    Column(Modifier.weight(1f)) {
                        NText(u.displayName.ifBlank { u.addr }, style = Nilaya.type.bodyLarge, maxLines = 1)
                        NMeta("@${u.addr}", maxLines = 1)
                    }
                }
            }
        }
        NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
            NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
            NButton("Done", onClick = { onDone(people.map { it.addr }.filter { it in picked } + picked.filter { a -> people.none { it.addr == a } }) })
        }
    }
}
