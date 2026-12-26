// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Later
import com.amolven.homewren.core.api.SendTimes
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.core.thisDevice
import com.amolven.homewren.core.text.now
import com.amolven.homewren.core.text.systemDateNames
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NChip
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.launch
import kotlinx.datetime.DatePeriod
import kotlinx.datetime.Instant
import kotlinx.datetime.LocalDate
import kotlinx.datetime.TimeZone
import kotlinx.datetime.atTime
import kotlinx.datetime.daysUntil
import kotlinx.datetime.isoDayNumber
import kotlinx.datetime.plus
import kotlinx.datetime.toInstant
import kotlinx.datetime.toLocalDateTime

// Send later (spec §7.1): my server sends the message at a time I choose, whether this phone is on or not.

/**
 * When, and the words: for a new message, or to change one that waits ([at] its time now). [file]: the attachment's
 * name, which makes the words its caption.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun LaterDialog(
    host: String, text: String, file: String? = null, at: String? = null, start: Instant = now(), onDismiss: () -> Unit,
    onSave: suspend (txn: String, at: Instant, text: String) -> Unit,
) {
    val use24 = use24Hour()
    val zone = remember { TimeZone.currentSystemDefault() }
    val quick = remember { SendTimes.quick(start, zone) }
    val first = remember { Times.parse(at)?.takeIf { it > start } ?: (if (quick.size > 2) quick[1] else quick[0]).at }
    var words by rememberSaveable { mutableStateOf(text) }
    var day by rememberSaveable { mutableStateOf(first.toLocalDateTime(zone).date.toString()) }
    var clock by rememberSaveable { mutableStateOf(SendTimes.clockText(first.toLocalDateTime(zone).time, use24)) }
    var calendar by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val sending = remember { Sending(host, onDismiss) }
    val date = LocalDate.parse(day)
    val chosen = SendTimes.parseClock(clock)?.let { date.atTime(it).toInstant(zone) }

    fun save() {
        sending.error = if (words.isBlank() && file == null) "Write the message first." else SendTimes.error(chosen, now())
        if (sending.error == null) scope.launch { sending.send { onSave(it, chosen!!, words) } }
    }
    NDialog(onDismiss = sending.outside(onDismiss), title = if (at == null) "Send later" else "Change") {
        if (file != null) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            NIcon(NIcons.File, tint = Nilaya.colors.muted, size = 20.dp)
            NText(file, maxLines = 1)
        }
        NTextField(words, { words = it; sending.edited() }, label = if (file != null) "Caption" else "Message", lines = 2)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            NText("When", style = Nilaya.type.section)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                quick.forEach { q ->
                    NChip(q.label, selected = chosen == q.at, onClick = {
                        q.at.toLocalDateTime(zone).let { day = it.date.toString(); clock = SendTimes.clockText(it.time, use24) }
                        calendar = false
                        sending.edited()
                    })
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                NButton(dayText(date, start, zone), onClick = { calendar = !calendar }, style = NButtonStyle.Secondary, icon = NIcons.Clock, modifier = Modifier.weight(1f))
                NTextField(clock, { clock = it; sending.edited() }, label = null, modifier = Modifier.weight(1f).semantics { contentDescription = "Time" }, placeholder = if (use24) "18:00" else "6:00 PM")
            }
            if (calendar) Calendar(date, start.toLocalDateTime(zone).date) { day = it.toString(); calendar = false; sending.edited() }
        }
        NMeta("Your server sends it, also when this $thisDevice is off.")
        SendRow(if (at == null) "Send later" else "Save", sending, onDismiss, ::save)
    }
}

/** "Today", "Tomorrow", "Sat, 9 Jan". */
private fun dayText(d: LocalDate, now: Instant, zone: TimeZone): String = when (now.toLocalDateTime(zone).date.daysUntil(d)) {
    0 -> "Today"
    1 -> "Tomorrow"
    else -> systemDateNames().let { "${it.weekday(d.dayOfWeek, short = true)}, ${d.dayOfMonth} ${it.month(d.month)}" }
}

/** A month to pick a day from, [today] to a year ahead. */
@Composable
private fun Calendar(chosen: LocalDate, today: LocalDate, onPick: (LocalDate) -> Unit) {
    val c = Nilaya.colors
    val names = remember { systemDateNames() }
    val last = today.plus(DatePeriod(years = 1))
    var month by remember { mutableStateOf(LocalDate(chosen.year, chosen.month, 1)) }
    val next = month.plus(DatePeriod(months = 1))
    val before = month.dayOfWeek.isoDayNumber - 1
    val days = month.daysUntil(next)
    Column {
        Row(verticalAlignment = Alignment.CenterVertically) {
            NIconButton(NIcons.Back, "Month before", onClick = { month = month.plus(DatePeriod(months = -1)) }, enabled = month > today, iconSize = 20.dp)
            NText("${names.month(month.month)} ${month.year}", style = Nilaya.type.bodyStrong.copy(textAlign = TextAlign.Center), modifier = Modifier.weight(1f))
            NIconButton(NIcons.ChevRight, "Month after", onClick = { month = next }, enabled = next <= last, iconSize = 20.dp)
        }
        for (week in 0..(before + days - 1) / 7) Row {
            for (n in 0..6) {
                val number = week * 7 + n - before + 1
                val d = if (number in 1..days) LocalDate(month.year, month.month, number) else null
                Box(modifier = Modifier.weight(1f).defaultMinSize(minHeight = 40.dp), contentAlignment = Alignment.Center) {
                    if (d == null) return@Box
                    val can = d in today..last
                    NText(
                        "$number", maxLines = 1, style = (if (d == chosen) Nilaya.type.bodyStrong else Nilaya.type.body).copy(textAlign = TextAlign.Center),
                        color = if (d == chosen) c.accentFg else if (can) c.fg else c.muted.copy(alpha = 0.45f),
                        modifier = Modifier.clip(CircleShape).background(if (d == chosen) c.accent else androidx.compose.ui.graphics.Color.Transparent)
                            .selectable(d == chosen, enabled = can, role = Role.Button) { onPick(d) }
                            .defaultMinSize(minWidth = 36.dp).padding(vertical = 8.dp)
                            .semantics { contentDescription = "${names.weekday(d.dayOfWeek, short = false)}, $number ${names.month(d.month)}" },
                    )
                }
            }
        }
    }
}

/** Above the message box: what waits in this chat. Opens the list. */
@Composable
fun LaterLine(list: List<Later>, onClick: () -> Unit) {
    if (list.isEmpty()) return
    val c = Nilaya.colors
    val zone = remember { TimeZone.currentSystemDefault() }
    val color = if (list.any { it.failed }) c.danger else c.muted
    Column {
        NDivider()
        Row(
            modifier = Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = "Show what is sent later", onClick = onClick).defaultMinSize(minHeight = 44.dp).padding(horizontal = 16.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            NIcon(if (list.any { it.failed }) NIcons.Alert else NIcons.Clock, tint = color, size = 18.dp)
            NText(SendTimes.summary(list, now(), zone, use24Hour()).replace('\n', ' '), color = color, maxLines = 1, modifier = Modifier.weight(1f))
            NIcon(NIcons.ChevRight, tint = c.muted, size = 18.dp)
        }
    }
}

/** What waits in this chat, each with Change, Send now and Delete. */
@Composable
fun LaterSheet(list: List<Later>, onDismiss: () -> Unit, onChange: (Later) -> Unit, onSendNow: (Later) -> Unit, onDelete: (Later) -> Unit) = SheetOverlay(onDismiss) {
    val c = Nilaya.colors
    val zone = remember { TimeZone.currentSystemDefault() }
    val use24 = use24Hour()
    NText("To send later", style = Nilaya.type.title, modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
    Column(modifier = Modifier.heightIn(max = 480.dp).verticalScroll(rememberScrollState())) {
        list.forEachIndexed { n, l ->
            if (n > 0) NDivider(Modifier.padding(horizontal = 16.dp))
            Column(modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                NText(SendTimes.state(l, now(), zone, use24), style = Nilaya.type.meta, color = if (l.failed) c.danger else c.muted)
                l.files.firstOrNull()?.let { f ->
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        NIcon(NIcons.File, tint = c.muted, size = 18.dp)
                        NText(f.name ?: "File", maxLines = 1)
                    }
                }
                l.body?.text?.takeIf { it.isNotBlank() }?.let { NText(it, style = Nilaya.type.bodyLarge, maxLines = 8) }
                if (!l.sending) Row(modifier = Modifier.padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    NButton("Change", onClick = { onChange(l) }, style = NButtonStyle.Secondary, compact = true)
                    NButton("Send now", onClick = { onSendNow(l) }, style = NButtonStyle.Secondary, compact = true)
                    NButton("Delete", onClick = { onDelete(l) }, style = NButtonStyle.Text, compact = true)
                }
            }
        }
    }
}
