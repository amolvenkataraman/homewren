package com.amolven.nilaya.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.window.DialogProperties
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.semantics.heading
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.ui.window.Dialog

/**
 * The window every overlay (dialog, sheet, photo viewer) opens in: a Compose Dialog laid out edge to edge
 * (`decorFitsSystemWindows = false`, so the window covers the whole screen, behind the system bars, on every phone
 * and ROM alike), with transparent bars and [dim] behind it ([OverlayWindowStyle]). [darkStatus] and [darkNav] say
 * what shows behind each bar, for its icons: by default the dimmed app (dark) when there is a dim, else the app's
 * own background. Its content places itself inside the insets. Back closes it; a tap outside closes it where the
 * content says so.
 */
@Composable
fun NOverlay(
    onDismiss: () -> Unit,
    dim: Float = 0.55f,
    darkStatus: Boolean? = null,
    darkNav: Boolean? = null,
    content: @Composable BoxScope.() -> Unit,
) {
    Dialog(onDismissRequest = onDismiss, properties = overlayProperties(dim)) {
        val behind = dim >= 0.4f || Nilaya.colors.bg.luminance() < 0.5f
        OverlayWindowStyle(darkStatus = darkStatus ?: behind, darkNav = darkNav ?: behind, dim = dim)
        Box(modifier = Modifier.fillMaxSize(), content = content)
    }
}

/**
 * The overlay window's own look: its system bars (icons light over [darkStatus] / [darkNav] content) and dim.
 * Platform code: on Android, the dialog window's bar colours, contrast scrims, bar icons and dim amount; an iOS port
 * has nothing to do.
 */
@Composable
expect fun OverlayWindowStyle(darkStatus: Boolean, darkNav: Boolean, dim: Float)

/** How the overlay's Dialog is laid out: over the whole screen on Android; over the whole app window, with [dim] behind it, on a computer. */
internal expect fun overlayProperties(dim: Float): DialogProperties

/** Taps here go nowhere: on a card or sheet over a scrim that closes the overlay when tapped. */
fun Modifier.keepTaps(): Modifier = pointerInput(Unit) { detectTapGestures { } }

/** Tapping here closes the overlay (the dimmed area around a dialog or above a sheet). */
private fun Modifier.closesOnTap(onDismiss: () -> Unit): Modifier = pointerInput(onDismiss) { detectTapGestures { onDismiss() } }

/**
 * A dialog (§3 Dialog): over the dimmed app, 24 dp in from the window's edges, radius 28 on the sheet colour, padding
 * 24, gap 16, an 8 dp shadow. [header] goes above the title (a 48 dp lock dot when it's about a lock); the title is
 * titleLarge. Closed by back or a tap outside. It sits inside the system bars, the cutout and the keyboard, at most
 * 560 dp wide, and scrolls when its content is taller than the room left (large font sizes, landscape, the keyboard).
 */
@Composable
fun NDialog(
    onDismiss: () -> Unit,
    title: String? = null,
    header: (@Composable () -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    NOverlay(onDismiss) {
        Box(
            modifier = Modifier.fillMaxSize().closesOnTap(onDismiss).windowInsetsPadding(WindowInsets.safeDrawing).padding(24.dp),
            contentAlignment = Alignment.Center,
        ) {
            val shape = RoundedCornerShape(Nilaya.radiusSheet)
            Column(
                modifier = Modifier.widthIn(max = 560.dp).fillMaxWidth().shadow(8.dp, shape).clip(shape).background(Nilaya.colors.sheet)
                    .keepTaps().verticalScroll(rememberScrollState()).padding(24.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                header?.invoke()
                if (title != null) NText(title, style = Nilaya.type.title, modifier = Modifier.semantics { heading() })
                content()
            }
        }
    }
}

/**
 * A sheet over the app ([NSheet] in an [NOverlay]): it rises from the bottom edge of the screen, its surface running
 * on under the navigation bar, and a tap above it or back closes it. Never taller than the room under the status bar.
 */
@Composable
fun NSheetOverlay(onDismiss: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    // The navigation bar sits over the sheet's own surface.
    NOverlay(onDismiss, darkNav = Nilaya.colors.sheet.luminance() < 0.5f) {
        Box(
            modifier = Modifier.fillMaxSize().closesOnTap(onDismiss)
                .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal)),
            contentAlignment = Alignment.BottomCenter,
        ) {
            NSheet(onDismiss = onDismiss, modifier = Modifier.keepTaps(), content = content)
        }
    }
}

/**
 * A bottom sheet (§3 Bottom sheet): the sheet colour, 28 dp top corners, an upward 2 dp shadow, a 32 × 4 dp drag
 * handle, then the [content] (callers pad it 8 24 16) and the navigation inset inside. On a wide screen it stays a
 * readable width instead of spanning the whole tablet.
 */
@Composable
fun NSheet(onDismiss: () -> Unit, modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    val shape = RoundedCornerShape(topStart = Nilaya.radiusSheet, topEnd = Nilaya.radiusSheet)
    Column(
        modifier = modifier
            .widthIn(max = 640.dp)
            .fillMaxWidth()
            .shadow(2.dp, shape)
            .clip(shape)
            .background(Nilaya.colors.sheet)
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom))
            .padding(bottom = 8.dp),
    ) {
        SheetHandle(onDismiss)
        content()
    }
}

/** The small bar at the top of a sheet: pull it down (or, with TalkBack, activate it) to close the sheet. */
@Composable
private fun SheetHandle(onDismiss: () -> Unit) {
    var pulled by remember { mutableFloatStateOf(0f) }
    val enough = with(LocalDensity.current) { 28.dp.toPx() }
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(24.dp)
            .draggable(
                orientation = Orientation.Vertical,
                state = rememberDraggableState { pulled += it },
                onDragStopped = { if (pulled > enough) onDismiss(); pulled = 0f },
            )
            .semantics { role = Role.Button; onClick(label = "Close") { onDismiss(); true } },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier.padding(top = 4.dp).size(width = 32.dp, height = 4.dp).clip(RoundedCornerShape(2.dp))
                .background(Nilaya.colors.borderStrong.copy(alpha = 0.7f)),
        )
    }
}
