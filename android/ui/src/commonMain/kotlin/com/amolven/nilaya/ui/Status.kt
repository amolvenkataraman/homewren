package com.amolven.nilaya.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.draw.clip

/**
 * Where a list stands, for its footer or for the whole screen while it is empty: loading, an error with a
 * retry, nothing there, or how many there were. One wording for every app.
 */
@Composable
fun NStatus(
    loading: Boolean,
    error: String?,
    ended: Boolean,
    count: Int,
    empty: String,
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
    noun: String = "item",
) {
    Column(
        modifier = modifier.fillMaxWidth().padding(16.dp).semantics { liveRegion = LiveRegionMode.Polite },
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        when {
            error != null -> {
                NMeta(error, color = Nilaya.colors.danger)
                NButton("Try again", onClick = onRetry, style = NButtonStyle.Secondary)
            }
            ended && count == 0 -> NText(empty, color = Nilaya.colors.muted)
            ended -> NMeta(if (count == 1) "1 $noun" else "${String.format("%,d", count)} ${noun}s")
            loading || !ended -> NMeta("Loading…")
        }
    }
}

/** How a [NBanner] reads: a note, something to be careful about, or something that stopped working. */
enum class NTone { Info, Warning, Danger }

/**
 * A banner in the flow under a header (§3 Banner): margin 0 16 8 (the caller's), radius 12, sf2, an icon, the text
 * in bodyMedium and an optional compact text button ("Retry"). Announced politely. [icon] overrides the tone's.
 */
@Composable
fun NBanner(
    text: String,
    modifier: Modifier = Modifier,
    tone: NTone = NTone.Info,
    action: String? = null,
    onAction: (() -> Unit)? = null,
    icon: NIcons? = null,
) {
    val c = Nilaya.colors
    val (defIcon, tint) = when (tone) {
        NTone.Info -> NIcons.Info to c.muted
        NTone.Warning -> NIcons.Alert to c.warning
        NTone.Danger -> NIcons.Alert to c.danger
    }
    Row(
        modifier = modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(c.surface2)
            .padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 8.dp)
            .semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        NIcon(icon ?: defIcon, tint = tint, size = 20.dp)
        NText(text, modifier = Modifier.weight(1f).padding(vertical = 4.dp), style = Nilaya.type.body, color = c.fg)
        if (action != null && onAction != null) NButton(action, onClick = onAction, style = NButtonStyle.Text, compact = true)
    }
}
