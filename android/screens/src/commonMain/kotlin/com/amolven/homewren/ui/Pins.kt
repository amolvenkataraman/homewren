// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

// Pinned messages (spec §6.14): the newest under the chat's bar, all of them in a sheet.

/** A pinned message as shown: who wrote it, when, and its words. */
data class PinnedView(val id: String, val from: String, val at: String, val text: String)

@Composable
fun PinsBar(pins: List<PinnedView>, onClick: () -> Unit) {
    val first = pins.firstOrNull() ?: return
    val c = Nilaya.colors
    Column {
        Row(
            modifier = Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = "Show pinned messages", onClick = onClick).defaultMinSize(minHeight = 44.dp).padding(horizontal = 16.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            NIcon(NIcons.Pushpin, tint = c.accent, size = 18.dp)
            NText(first.text.replace('\n', ' '), maxLines = 1, modifier = Modifier.weight(1f))
            if (pins.size > 1) NMeta("${pins.size} pinned", maxLines = 1)
            NIcon(NIcons.ChevRight, tint = c.muted, size = 18.dp)
        }
        NDivider()
    }
}

/** Every pinned message: a tap goes to it, the cross unpins it for everyone ([onUnpin] null: I can't). */
@Composable
fun PinsSheet(pins: List<PinnedView>, onDismiss: () -> Unit, onOpen: (String) -> Unit, onUnpin: ((String) -> Unit)?) = SheetOverlay(onDismiss) {
    NText("Pinned messages", style = Nilaya.type.title, modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
    Column(modifier = Modifier.heightIn(max = 480.dp).verticalScroll(rememberScrollState())) {
        pins.forEach { p ->
            Row(modifier = Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Column(
                    modifier = Modifier.weight(1f).clickable(role = Role.Button, onClickLabel = "Go to the message") { onOpen(p.id) }.padding(start = 16.dp, end = 8.dp, top = 10.dp, bottom = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    NMeta("${p.from} · ${p.at}", maxLines = 1)
                    NText(p.text, style = Nilaya.type.bodyLarge, maxLines = 5)
                }
                if (onUnpin != null) NIconButton(NIcons.Close, "Unpin", onClick = { onUnpin(p.id) }, tint = Nilaya.colors.muted, iconSize = 20.dp)
            }
        }
    }
}
