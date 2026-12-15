package com.amolven.nilaya.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp

/**
 * One row of a list (§3 ListItem): at least 56 dp (72 with a second line), padding 8/16; a leading icon at 24 dp in
 * fg2 (or an avatar / lock dot, 40 dp) and the title in bodyLarge, the second line in bodyMedium fg2; trailing content
 * (a chevron, a switch, a text button, a tag). The whole row is the touch target.
 */
@Composable
fun NListRow(
    title: String,
    modifier: Modifier = Modifier,
    meta: String? = null,
    leading: (@Composable () -> Unit)? = null,
    trailing: (@Composable () -> Unit)? = null,
    onClick: (() -> Unit)? = null,
    icon: NIcons? = null,
    titleColor: Color? = null,
    strong: Boolean = false,
    enabled: Boolean = true,
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = if (meta != null) 72.dp else 56.dp)
            .alpha(if (enabled) 1f else 0.6f)
            .then(if (onClick != null) Modifier.clickable(enabled = enabled, role = Role.Button, onClick = onClick) else Modifier)
            .padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(if (icon != null) 16.dp else 12.dp),
    ) {
        if (icon != null) NIcon(icon, tint = titleColor ?: Nilaya.colors.muted)
        leading?.invoke()
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            NText(title, style = if (strong) Nilaya.type.bodyLargeStrong else Nilaya.type.bodyLarge, color = titleColor ?: Nilaya.colors.fg, maxLines = 2)
            if (meta != null) NText(meta, style = Nilaya.type.body, color = Nilaya.colors.muted, maxLines = 3)
        }
        trailing?.invoke()
    }
}

/** A row's trailing chevron. */
@Composable
fun NChevron() = NIcon(NIcons.ChevRight, tint = Nilaya.colors.muted, size = 20.dp)

/**
 * A row in a menu of actions (§3 Message actions' menu): a 22 dp icon in fg2, a 14 dp gap and the label in
 * bodyLarge; an optional line under it. [danger] puts both in err.
 */
@Composable
fun NActionRow(icon: NIcons, title: String, meta: String? = null, danger: Boolean = false, enabled: Boolean = true, onClick: () -> Unit) {
    val c = Nilaya.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .alpha(if (enabled) 1f else 0.45f)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        NIcon(icon, tint = if (danger) c.danger else c.muted, size = 22.dp)
        Column(modifier = Modifier.weight(1f)) {
            NText(title, style = Nilaya.type.bodyLarge, color = if (danger) c.danger else c.fg, maxLines = 2)
            if (!meta.isNullOrEmpty()) NText(meta, style = Nilaya.type.body, color = c.muted, maxLines = 2)
        }
    }
}

/** A fact with its name on the left ("Camera", "Place"), as in a details panel. */
@Composable
fun NFactRow(label: String, content: @Composable () -> Unit) {
    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        NMeta(label, modifier = Modifier.width(76.dp).padding(top = 2.dp))
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) { content() }
    }
}
