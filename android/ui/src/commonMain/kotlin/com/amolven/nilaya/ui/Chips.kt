package com.amolven.nilaya.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp

/** A filter chip (§4.10 Search): 32 dp, radius 8, an olv outline; selected, the accent container with a check. */
@Composable
fun NChip(
    text: String,
    modifier: Modifier = Modifier,
    selected: Boolean = false,
    onClick: (() -> Unit)? = null,
) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(8.dp)
    Row(
        modifier = modifier
            .defaultMinSize(minHeight = 32.dp)
            .clip(shape)
            .background(if (selected) c.accentSoft else Color.Transparent)
            .border(1.dp, if (selected) c.accentSoft else c.border, shape)
            .then(if (onClick != null) Modifier.selectable(selected = selected, role = Role.Checkbox, onClick = onClick) else Modifier)
            .padding(horizontal = 12.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (selected) NIcon(NIcons.Check, tint = c.onAccentSoft, size = 16.dp, stroke = 2.4f)
        NText(text, style = Nilaya.type.bodyStrong, color = if (selected) c.onAccentSoft else c.fg, maxLines = 1)
    }
}

/**
 * A round-ended toggle in a row of choices (year chips over the map, the timeline's legend). [solid] fills
 * the chosen one with the accent, for pills that sit over a map or photo; otherwise it is tinted.
 */
@Composable
fun NPill(
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    solid: Boolean = false,
    content: @Composable RowScope.(fg: Color) -> Unit,
) {
    val c = Nilaya.colors
    val (fill, fg) = when {
        selected && solid -> c.accent to c.accentFg
        selected -> c.accentSoft to c.fg
        solid -> c.surface to c.fg
        else -> Color.Transparent to c.muted
    }
    Row(
        modifier = modifier
            .defaultMinSize(minHeight = 32.dp)
            .clip(RoundedCornerShape(50))
            .background(fill)
            .selectable(selected = selected, role = Role.Checkbox, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 5.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) { content(fg) }
}

/** One of a row of choices: the accent container with a 2 dp accent border when chosen, else sf with an olv border. */
@Composable
fun NChoiceCell(text: String, selected: Boolean, modifier: Modifier = Modifier, enabled: Boolean = true, onClick: () -> Unit) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(12.dp)
    Box(
        modifier = modifier
            .defaultMinSize(minHeight = Nilaya.touch)
            .clip(shape)
            .background(if (selected) c.accentSoft else c.surface)
            .border(if (selected) 2.dp else 1.dp, if (selected) c.accent else c.border, shape)
            .selectable(selected = selected, enabled = enabled, role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = 4.dp, vertical = 8.dp),
        contentAlignment = Alignment.Center,
    ) {
        NText(
            text, style = Nilaya.type.bodyStrong.copy(textAlign = androidx.compose.ui.text.style.TextAlign.Center),
            color = if (selected) c.onAccentSoft else if (enabled) c.fg else c.muted.copy(alpha = 0.45f), maxLines = 2,
        )
    }
}
