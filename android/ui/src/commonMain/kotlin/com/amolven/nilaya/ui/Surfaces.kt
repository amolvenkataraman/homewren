package com.amolven.nilaya.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** A card (§3 Card): sf with a 1 dp olv border, radius 16, padding 16. */
@Composable
fun NCard(modifier: Modifier = Modifier, padding: Dp = 16.dp, content: @Composable ColumnScope.() -> Unit) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(Nilaya.radiusCard)
    Column(
        modifier = modifier
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.border, shape)
            .padding(padding),
        content = content,
    )
}

/** An inline notice (§3 Card): sf2, no border, radius 12. */
@Composable
fun NNotice(modifier: Modifier = Modifier, color: androidx.compose.ui.graphics.Color = Nilaya.colors.surface2, content: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier = modifier.clip(RoundedCornerShape(12.dp)).background(color).padding(horizontal = 16.dp, vertical = 12.dp),
        content = content,
    )
}

/** A hairline between groups of rows. */
@Composable
fun NDivider(modifier: Modifier = Modifier) {
    Box(modifier = modifier.fillMaxWidth().height(1.dp).background(Nilaya.colors.border))
}

/**
 * Someone's initials (§2.3): white, medium weight, 0.4 of the size, on their own colour ([NAvatarColors.of] by
 * default). People are circles; [group]s are rounded squares (30% corners), so the shape tells them apart without
 * colour. [description] names them for TalkBack.
 */
@Composable
fun NAvatar(
    initials: String,
    description: String,
    modifier: Modifier = Modifier,
    size: Dp = 40.dp,
    color: androidx.compose.ui.graphics.Color = NAvatarColors.of(description),
    group: Boolean = false,
    onClick: (() -> Unit)? = null,
) {
    val shape = if (group) RoundedCornerShape(30) else CircleShape
    Box(
        modifier = modifier.size(size).clip(shape).background(color)
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        val fs = (size.value * 0.4f)
        NText(
            initials,
            style = Nilaya.type.label.copy(fontSize = androidx.compose.ui.unit.TextUnit(fs, androidx.compose.ui.unit.TextUnitType.Sp) / androidx.compose.ui.platform.LocalDensity.current.fontScale, lineHeight = androidx.compose.ui.unit.TextUnit(fs * 1.2f, androidx.compose.ui.unit.TextUnitType.Sp) / androidx.compose.ui.platform.LocalDensity.current.fontScale),
            color = androidx.compose.ui.graphics.Color.White, maxLines = 1,
        )
    }
}
