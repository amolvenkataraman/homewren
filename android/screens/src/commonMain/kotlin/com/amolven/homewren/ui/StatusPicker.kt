package com.amolven.homewren.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.state.OwnStatus
import com.amolven.homewren.core.state.StatusExpiry
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NPresenceDot
import com.amolven.nilaya.ui.NSheetOverlay
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

/** What each status means, under its name in the picker. */
fun statusExplanation(s: OwnStatus): String = when (s) {
    OwnStatus.Auto -> "Online while you use the app, away when you don't."
    OwnStatus.Away -> "You'll appear away, even while you use the app."
    OwnStatus.Dnd -> "No notification sounds or pop-ups; calls show in the app without ringing. Mentions still count as unread."
    OwnStatus.Invisible -> "You'll appear offline to everyone, here and on other servers, but you can still use the app as usual."
}

/**
 * Your status (§6.12), from your own avatar: Automatic (online), Away, Do not disturb or Invisible, each with its
 * indicator; the last three then ask how long. [onPick] gets the status and, for all but Automatic, the expiry.
 * [initialPick] opens straight on the "how long" step (renders).
 */
@Composable
fun StatusSheet(
    current: OwnStatus,
    onDismiss: () -> Unit,
    onPick: (OwnStatus, StatusExpiry?) -> Unit,
    initialPick: OwnStatus? = null,
) {
    var picking by remember { mutableStateOf(initialPick) }
    NSheetOverlay(onDismiss) {
        StatusSheetContent(current, picking, onChoose = { s -> if (s == OwnStatus.Auto) onPick(s, null) else picking = s }, onBack = { picking = null }, onExpiry = { s, e -> onPick(s, e) })
    }
}

/** The sheet's content, also drawn without the overlay for renders. */
@Composable
fun StatusSheetContent(
    current: OwnStatus,
    picking: OwnStatus?,
    onChoose: (OwnStatus) -> Unit,
    onBack: () -> Unit,
    onExpiry: (OwnStatus, StatusExpiry) -> Unit,
) {
    val c = Nilaya.colors
    Column(modifier = Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(bottom = 8.dp)) {
        if (picking == null) {
            NText("Your status", style = Nilaya.type.title, modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 4.dp, bottom = 8.dp).semantics { heading() })
            OwnStatus.entries.forEach { s ->
                NListRow(
                    title = s.label + if (s == OwnStatus.Auto) " (Online)" else "",
                    meta = statusExplanation(s),
                    leading = { StatusGlyph(s) },
                    trailing = if (s == current) { { NIcon(NIcons.Check, tint = c.accent, size = 22.dp, description = "Current") } } else null,
                    onClick = { onChoose(s) },
                )
            }
        } else {
            Row(modifier = Modifier.fillMaxWidth().padding(start = 8.dp, end = 24.dp, top = 0.dp, bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                NIconButton(NIcons.Back, "Back to statuses", onClick = onBack)
                StatusGlyph(picking)
                NText(picking.label, style = Nilaya.type.title, modifier = Modifier.padding(start = 12.dp).semantics { heading() })
            }
            if (picking != OwnStatus.Away) {
                NMeta(statusExplanation(picking), modifier = Modifier.padding(start = 24.dp, end = 24.dp, bottom = 8.dp))
            }
            NText("For how long?", style = Nilaya.type.label, color = c.muted, modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 4.dp, bottom = 4.dp))
            StatusExpiry.entries.forEach { e ->
                // Indented to the sheet's text (24 dp).
                NListRow(title = e.label, modifier = Modifier.padding(horizontal = 8.dp), onClick = { onExpiry(picking, e) })
            }
        }
    }
}

/** A status's indicator, at list size, on the sheet's colour. */
@Composable
fun StatusGlyph(s: OwnStatus) {
    Box(modifier = Modifier.size(40.dp), contentAlignment = Alignment.Center) {
        NPresenceDot(s.shows.toN(), size = 16.dp, ring = Nilaya.colors.sheet, ringWidth = 0.dp)
    }
}

/**
 * Your status under your name (Account): its indicator and "Do not disturb · until 14:30"; a tap opens the picker.
 */
@Composable
fun StatusLine(text: String, status: OwnStatus, shows: com.amolven.homewren.core.state.PresenceState, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    Row(
        modifier = modifier.clip(RoundedCornerShape(16.dp))
            .clickable(role = Role.Button, onClickLabel = "Change your status", onClick = onClick).padding(horizontal = 12.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        NPresenceDot(shows.toN(), size = 12.dp, ring = c.bg, ringWidth = 0.dp)
        NText(text, style = Nilaya.type.body, color = c.fg, maxLines = 1)
        NIcon(NIcons.ChevDown, tint = c.muted, size = 18.dp)
    }
}
