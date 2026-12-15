package com.amolven.nilaya.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading

/**
 * The bar at the top of a screen (§3 TopAppBar): 64 dp, horizontal padding 4. [onBack] shows the back arrow;
 * [leading] sits after it (a chat's 40 dp avatar); [subtitle] goes 3 dp under the title (a chat's lock pill and
 * network chip). [large] is the list header's and sub-screens' headline title; otherwise titleMedium. Tapping the
 * title area runs [onTitleClick]. The actions sit side by side with no gap (each a 48 dp target), so on a narrow
 * phone or at a large font size the title keeps as much room as it can.
 */
@Composable
fun NAppBar(
    title: String,
    modifier: Modifier = Modifier,
    onBack: (() -> Unit)? = null,
    subtitle: (@Composable () -> Unit)? = null,
    leading: (@Composable () -> Unit)? = null,
    large: Boolean = subtitle == null && leading == null,
    onTitleClick: (() -> Unit)? = null,
    trailing: @Composable RowScope.() -> Unit = {},
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
            .padding(start = if (onBack != null) 4.dp else 16.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (onBack != null) NIconButton(NIcons.Back, "Back", onBack)
        Row(
            modifier = Modifier.weight(1f)
                .then(if (onTitleClick != null) Modifier.clip(RoundedCornerShape(12.dp)).clickable(role = Role.Button, onClick = onTitleClick) else Modifier)
                .padding(start = if (onBack != null) 4.dp else 0.dp, end = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            leading?.invoke()
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                NText(
                    title, style = if (large) Nilaya.type.headline else Nilaya.type.heading, maxLines = 1,
                    modifier = Modifier.semantics { heading() },
                )
                subtitle?.invoke()
            }
        }
        trailing()
    }
}

/** A thin bar showing how much of something is done; [fraction] is 0 to 1. */
@Composable
fun NProgress(fraction: Float, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    val done = fraction.coerceIn(0f, 1f)
    Box(
        modifier = modifier.fillMaxWidth().height(4.dp).background(c.surface2)
            .semantics { progressBarRangeInfo = ProgressBarRangeInfo(done, 0f..1f) },
    ) {
        Box(modifier = Modifier.fillMaxWidth(done).fillMaxHeight().background(c.accent))
    }
}
