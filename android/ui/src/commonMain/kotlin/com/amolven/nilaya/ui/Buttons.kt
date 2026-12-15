package com.amolven.nilaya.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.ui.draw.shadow
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp

/**
 * How a button looks (§3 Buttons): [Primary] filled in the accent (one per screen, the main action), [Tonal] on the
 * accent container, [Secondary] outlined, [Text] just the accent label, [Danger] filled red, [DangerOutlined] a red
 * outline ("Sign out all other devices").
 */
enum class NButtonStyle { Primary, Tonal, Secondary, Text, Danger, DangerOutlined }

/**
 * A button: a full pill, 48 dp tall (40 dp when [compact], inside cards; still a 48 dp target), its label in
 * labelLarge. It grows with the text, so large font sizes never clip it; squeezed narrower than its label, the label
 * wraps onto a second line. Put two or more side by side in an [NButtonRow]. Disabled filled buttons turn sf3/fg2.
 */
@Composable
fun NButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    style: NButtonStyle = NButtonStyle.Primary,
    enabled: Boolean = true,
    icon: NIcons? = null,
    compact: Boolean = false,
) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(50)
    val filled = style == NButtonStyle.Primary || style == NButtonStyle.Tonal || style == NButtonStyle.Danger
    val (fill, fg) = when {
        !enabled && filled -> c.surface3 to c.muted
        style == NButtonStyle.Primary -> c.accent to c.accentFg
        style == NButtonStyle.Tonal -> c.accentSoft to c.onAccentSoft
        style == NButtonStyle.Danger -> c.dangerFill to c.dangerFg
        style == NButtonStyle.DangerOutlined -> Color.Transparent to c.danger
        else -> Color.Transparent to c.accent
    }
    val border = when (style) {
        NButtonStyle.Secondary -> c.borderStrong
        NButtonStyle.DangerOutlined -> c.danger
        else -> null
    }
    Row(
        modifier = modifier
            .alpha(if (enabled || filled) 1f else 0.38f)
            .defaultMinSize(minHeight = if (compact) 40.dp else 48.dp)
            .clip(shape)
            .background(fill)
            .then(if (border != null) Modifier.border(1.dp, border, shape) else Modifier)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = if (style == NButtonStyle.Text) 12.dp else if (compact) 16.dp else 24.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (icon != null) NIcon(icon, tint = fg, size = 20.dp)
        NText(text, style = Nilaya.type.button.copy(textAlign = TextAlign.Center), color = fg, maxLines = 2)
    }
}

/**
 * A dialog's or a form's buttons, the main one last: side by side at the end of the row (or sharing the row equally,
 * with [fill]) when their labels fit, else stacked full width with the main one on top, as on a phone with a large
 * font size or display size. Never squeezes a label into "Sign in any…".
 */
@Composable
fun NButtonRow(modifier: Modifier = Modifier, fill: Boolean = false, content: @Composable () -> Unit) {
    Layout(content = content, modifier = modifier.fillMaxWidth()) { measurables, constraints ->
        val gap = 8.dp.roundToPx()
        val width = constraints.maxWidth
        val natural = measurables.map { it.maxIntrinsicWidth(constraints.maxHeight) }
        val fits = natural.sum() + gap * (measurables.size - 1).coerceAtLeast(0) <= width
        if (fits) {
            val share = if (measurables.isEmpty()) 0 else (width - gap * (measurables.size - 1)) / measurables.size
            val placeables = measurables.mapIndexed { i, m ->
                val w = if (fill) share else natural[i]
                m.measure(Constraints.fixedWidth(w))
            }
            val height = placeables.maxOfOrNull { it.height } ?: 0
            layout(width, height) {
                var x = if (fill) 0 else width - (placeables.sumOf { it.width } + gap * (placeables.size - 1))
                placeables.forEach { p ->
                    p.placeRelative(x, (height - p.height) / 2)
                    x += p.width + gap
                }
            }
        } else {
            val placeables = measurables.map { it.measure(Constraints.fixedWidth(width)) }.asReversed()
            val height = placeables.sumOf { it.height } + gap * (placeables.size - 1)
            layout(width, height) {
                var y = 0
                placeables.forEach { p ->
                    p.placeRelative(0, y)
                    y += p.height + gap
                }
            }
        }
    }
}

/** Where an icon button sits: on the app's surfaces, or over a photo (a dark disc behind a white icon). */
enum class NIconButtonStyle { Plain, OverPhoto }

/** A round button that is only an icon (48 dp, a 24 dp icon); [label] is what TalkBack says, so it is required. */
@Composable
fun NIconButton(
    icon: NIcons,
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    tint: Color = Nilaya.colors.fg,
    style: NIconButtonStyle = NIconButtonStyle.Plain,
    enabled: Boolean = true,
    iconSize: androidx.compose.ui.unit.Dp = 24.dp,
) {
    Box(
        modifier = modifier
            .size(Nilaya.touch)
            .alpha(if (enabled) 1f else 0.38f)
            .clip(CircleShape)
            .then(if (style == NIconButtonStyle.OverPhoto) Modifier.background(Nilaya.scrim) else Modifier)
            .clickable(enabled = enabled, role = Role.Button, onClickLabel = label, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) { NIcon(icon, tint = if (style == NIconButtonStyle.OverPhoto) Color.White else tint, description = label, size = iconSize) }
}

/**
 * The floating action button (§3 FAB): 56 dp, radius 16, the accent, a 3 dp shadow. With [text] it is the extended
 * FAB ("Next", "Invite").
 */
@Composable
fun NFab(icon: NIcons, label: String, onClick: () -> Unit, modifier: Modifier = Modifier, text: String? = null) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(16.dp)
    Row(
        modifier = modifier
            .shadow(3.dp, shape)
            .clip(shape)
            .background(c.accent)
            .clickable(role = Role.Button, onClickLabel = label, onClick = onClick)
            .defaultMinSize(minWidth = 56.dp, minHeight = 56.dp)
            .padding(start = if (text != null) 16.dp else 0.dp, end = if (text != null) 20.dp else 0.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (text != null) {
            NText(text, style = Nilaya.type.button, color = c.accentFg, maxLines = 1)
            NIcon(icon, tint = c.accentFg, size = 22.dp, description = null)
        } else {
            NIcon(icon, tint = c.accentFg, size = 26.dp, description = label)
        }
    }
}
