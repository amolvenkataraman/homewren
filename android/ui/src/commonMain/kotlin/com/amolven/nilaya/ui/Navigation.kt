package com.amolven.nilaya.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.layoutId
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

/** One section of an app in its navigation. */
class NNavItem(val label: String, val icon: NIcons)

/** Wider than this, an app's sections move from a bar at the bottom to a rail at the side (tablets, unfolded foldables, landscape). */
val NRailWidth = 600.dp

/** True inside the section on screen. Sections stay alive when hidden, so their back handlers check this. */
val LocalTabActive = compositionLocalOf { true }

/** Back handling for something inside a section: only while that section is on screen. */
@Composable
fun TabBackHandler(enabled: Boolean = true, onBack: () -> Unit) {
    PlatformBackHandler(enabled = enabled && LocalTabActive.current, onBack = onBack)
}

/**
 * An app's frame: its sections and the navigation between them, a bar at the bottom on a phone and a rail at
 * the side on a wide screen. Each section is composed the first time it is opened and then kept alive while
 * hidden (only the one on screen is measured and drawn), so going back finds it where it was.
 *
 * The frame keeps content out of the system bars and display cutouts on every side; sections draw inside it
 * and need no insets of their own. [top] (a banner for the whole app) sits above the sections.
 */
@Composable
fun NTabsScaffold(
    items: List<NNavItem>,
    selected: Int,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
    top: @Composable () -> Unit = {},
    content: @Composable (Int) -> Unit,
) {
    BoxWithConstraints(
        modifier = modifier.fillMaxSize().background(Nilaya.colors.bg)
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal)),
    ) {
        val wide = maxWidth >= NRailWidth
        val sections = @Composable { m: Modifier ->
            Column(modifier = m.statusBarsPadding()) {
                top()
                Box(modifier = Modifier.weight(1f)) { KeepAliveTabs(selected, content) }
            }
        }
        if (wide) {
            Row(modifier = Modifier.fillMaxSize()) {
                NNavRail(items, selected, onSelect)
                Box(modifier = Modifier.fillMaxHeight().width(1.dp).background(Nilaya.colors.border))
                sections(Modifier.weight(1f).navigationBarsPadding())
            }
        } else {
            Column(modifier = Modifier.fillMaxSize()) {
                sections(Modifier.weight(1f))
                NNavBar(items, selected, onSelect)
            }
        }
    }
}

@Composable
private fun KeepAliveTabs(selected: Int, content: @Composable (Int) -> Unit) {
    val opened = remember { mutableStateListOf(selected) }
    if (selected !in opened) opened += selected
    Layout(content = {
        for (tab in opened) {
            key(tab) {
                Box(modifier = Modifier.layoutId(tab)) {
                    CompositionLocalProvider(LocalTabActive provides (tab == selected)) { content(tab) }
                }
            }
        }
    }) { measurables, constraints ->
        val shown = measurables.firstOrNull { it.layoutId == selected }?.measure(constraints)
        layout(constraints.maxWidth, constraints.maxHeight) { shown?.place(0, 0) }
    }
}

/** The bar at the bottom of an app on a phone: one entry per section. It sits above the system's gesture bar. */
@Composable
fun NNavBar(items: List<NNavItem>, selected: Int, onSelect: (Int) -> Unit, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    Column(modifier = modifier.fillMaxWidth().background(c.surface)) {
        NDivider()
        Row(modifier = Modifier.fillMaxWidth().navigationBarsPadding().defaultMinSize(minHeight = 60.dp)) {
            items.forEachIndexed { index, item ->
                NavEntry(item, index == selected, { onSelect(index) }, Modifier.weight(1f).padding(vertical = 6.dp))
            }
        }
    }
}

/** The rail at the side of an app on a wide screen. */
@Composable
fun NNavRail(items: List<NNavItem>, selected: Int, onSelect: (Int) -> Unit, modifier: Modifier = Modifier) {
    Column(
        modifier = modifier.fillMaxHeight().width(88.dp).background(Nilaya.colors.surface).statusBarsPadding().navigationBarsPadding()
            .padding(vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        items.forEachIndexed { index, item ->
            NavEntry(item, index == selected, { onSelect(index) }, Modifier.fillMaxWidth().padding(vertical = 4.dp))
        }
    }
}

@Composable
private fun NavEntry(item: NNavItem, on: Boolean, onClick: () -> Unit, modifier: Modifier) {
    val c = Nilaya.colors
    Column(
        modifier = modifier.selectable(selected = on, role = Role.Tab, onClick = onClick),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(2.dp, Alignment.CenterVertically),
    ) {
        Box(
            modifier = Modifier
                .clip(RoundedCornerShape(50))
                .background(if (on) c.accentSoft else Color.Transparent)
                .padding(horizontal = 18.dp, vertical = 3.dp),
        ) { NIcon(item.icon, tint = if (on) c.accent else c.muted, size = 20.dp) }
        NText(
            item.label,
            style = Nilaya.type.meta.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal),
            color = if (on) c.fg else c.muted,
            maxLines = 1,
        )
    }
}

/**
 * The system back gesture or button, while [enabled]. Platform code: androidx.activity's BackHandler on Android;
 * an iOS port maps it to its own back navigation (or makes it a no-op and relies on on-screen back buttons).
 */
@Composable
expect fun PlatformBackHandler(enabled: Boolean = true, onBack: () -> Unit)
