// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.AccountLimits
import com.amolven.homewren.core.api.Reaches
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NSwitchRow
import com.amolven.nilaya.ui.NTextField

// What an account may do (spec §6.15) and who it can talk to (§6.10), for admins: one form, for someone's account and
// for what new accounts start with.

/** [reach] is left out for a child: their guardians set it. */
@Composable
fun LimitsForm(reach: String?, limits: AccountLimits, busy: Boolean, onCancel: () -> Unit, onSave: (reach: String?, limits: AccountLimits) -> Unit) {
    var r by remember { mutableStateOf(reach) }
    var rules by remember { mutableStateOf(limits) }
    var perDay by remember { mutableStateOf(limits.newPerDay?.toString().orEmpty()) }
    var perHour by remember { mutableStateOf(limits.perHour?.toString().orEmpty()) }
    val day = AccountLimits.readCount(perDay)
    val hour = AccountLimits.readCount(perHour)
    val now = rules.copy(newPerDay = day.n, perHour = hour.n)
    val side = Modifier.padding(horizontal = 16.dp)
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        if (reach != null) {
            NSectionLabel("Can talk to", side)
            Column(modifier = side.padding(top = 4.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Reaches.all.forEach { v -> OptionCard(Reaches.label(v), null, selected = r == v, enabled = !busy) { r = v } }
            }
        }
        NSectionLabel("May do", Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp))
        ChoiceRow("Calls", null, AccountLimits.rules, rules.calls, enabled = !busy) { rules = rules.copy(calls = it) }
        ChoiceRow("Attachments", "Sent and opened", AccountLimits.rules, rules.files, enabled = !busy) { rules = rules.copy(files = it) }
        NSwitchRow("Bots and bridges of their own", rules.links == null, { rules = rules.copy(links = if (it) null else AccountLimits.OFF) }, enabled = !busy)
        Column(modifier = side.padding(top = 8.dp), verticalArrangement = Arrangement.spacedBy(16.dp)) {
            CountField("New people outside, a day", "People on other servers they write to first. 0: only answer.", perDay, day.ok) { perDay = it }
            CountField("Messages outside, an hour", "To chats with someone who isn’t on this server.", perHour, hour.ok) { perHour = it }
            if (reach != null) NButton("Fill in for a friend", style = NButtonStyle.Secondary, enabled = !busy, onClick = {
                r = AccountLimits.friendReach
                rules = AccountLimits.friend
                perDay = AccountLimits.friend.newPerDay.toString()
                perHour = AccountLimits.friend.perHour.toString()
            })
            NButtonRow {
                NButton("Cancel", onClick = onCancel, style = NButtonStyle.Text)
                NButton("Save", onClick = { onSave(r, now) }, enabled = !busy && day.ok && hour.ok && (r != reach || now != limits))
            }
        }
    }
}

@Composable
private fun CountField(label: String, about: String, value: String, ok: Boolean, onChange: (String) -> Unit) =
    NTextField(value, onChange, label = label, placeholder = "No limit", keyboardType = KeyboardType.Number, helper = about, error = if (ok) null else "A whole number up to 100000, or empty.")
