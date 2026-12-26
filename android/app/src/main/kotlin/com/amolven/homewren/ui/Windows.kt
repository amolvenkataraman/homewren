// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import android.content.res.Configuration
import android.graphics.Color
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.ui.Alignment
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.NNoticeHost
import com.amolven.nilaya.ui.NNotices
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.background
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import com.amolven.nilaya.ui.Nilaya
import com.amolven.nilaya.ui.NilayaTheme

// How each window is set up. MainActivity and CallActivity go through these, and so do the renders made on the
// computer (app/src/test/.../shots), so the renders can't drift from what the phone shows: the same window theme,
// edge to edge, the same system bar icons and the same insets.

/**
 * The app's window: edge to edge, with the system bar icons following the phone's light or dark setting as
 * [NilayaTheme] does, and Nilaya's background under everything, behind the system bars too.
 *
 * The bars are asked for as plainly light or dark, not "auto": with "auto", Android enforces contrast on a
 * three-button navigation bar (Samsung's default) and lays its own translucent scrim over the app there, a white or
 * grey band at the bottom of every screen. The activity is recreated when the phone switches between light and dark,
 * so this is chosen again each time.
 */
fun ComponentActivity.showApp(content: @Composable () -> Unit) {
    val dark = (resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
    val bars = if (dark) SystemBarStyle.dark(Color.TRANSPARENT) else SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT)
    enableEdgeToEdge(statusBarStyle = bars, navigationBarStyle = bars)
    setContent { AppFrame(content = content) }
}

/**
 * Nilaya's colours (the phone's light or dark setting) and background, filling the window, with the app's notes
 * ([NNotices]) over everything, above the navigation bar, the keyboard and a chat's composer.
 */
@Composable
fun AppFrame(dark: Boolean = isSystemInDarkTheme(), content: @Composable () -> Unit) {
    val context = androidx.compose.ui.platform.LocalContext.current
    // The system's "Remove animations" (animator duration scale 0) is reduce motion (§5).
    val still = remember(context) {
        android.provider.Settings.Global.getFloat(context.contentResolver, android.provider.Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f
    }
    NilayaTheme(dark = dark) {
        androidx.compose.runtime.CompositionLocalProvider(com.amolven.nilaya.ui.LocalReduceMotion provides still) {
            Box(modifier = Modifier.fillMaxSize().background(Nilaya.colors.bg)) {
                content()
                NNoticeHost(Modifier.align(Alignment.BottomCenter).windowInsetsPadding(WindowInsets.safeDrawing).padding(bottom = 76.dp))
            }
        }
    }
}

/**
 * The call window: always dark (in a light phone too), so the system bar icons are always light; its window theme
 * (Theme.Homewren.Call) is dark too, so it never flashes white over the lock screen.
 */
fun ComponentActivity.showCall(content: @Composable () -> Unit) {
    enableEdgeToEdge(SystemBarStyle.dark(Color.TRANSPARENT), SystemBarStyle.dark(Color.TRANSPARENT))
    setContent { NilayaTheme(dark = true) { content() } }
}
