package com.amolven.nilaya.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.LocalIndication
import androidx.compose.foundation.text.LocalAutofillHighlightColor
import androidx.compose.foundation.text.selection.LocalTextSelectionColors
import androidx.compose.foundation.text.selection.TextSelectionColors
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

val LocalNilayaColors = staticCompositionLocalOf { NilayaTokens.Light }

/** Entry point to the design system: `Nilaya.colors.accent`, `Nilaya.type.body`, `Nilaya.radius`. */
object Nilaya {
    val colors: NilayaColors
        @Composable @ReadOnlyComposable get() = LocalNilayaColors.current

    val type = NilayaType
    val radius: Dp = NilayaTokens.Radius
    val radiusSm: Dp = NilayaTokens.RadiusSm

    /** Smallest size for anything tappable. */
    val touch: Dp = 48.dp

    /** Behind white text and icons drawn over a photo (badges, the viewer's buttons): readable on any picture. */
    val scrim: Color = Color(0x99000000)

    /** Cards, menus, the FAB, call tiles. */
    val radiusCard: Dp = 16.dp
    /** Bubbles. */
    val radiusBubble: Dp = 20.dp
    /** Bottom sheets' top corners and dialogs. */
    val radiusSheet: Dp = 28.dp
}

/**
 * The app's font: Roboto, bundled on Android (the web app uses the system font, which is Roboto on most phones, but
 * not on every maker's ROM), so text looks the same on every phone. Null: the platform's default.
 */
expect val NilayaFont: FontFamily?

/** The type scale (mobile-design/SPEC.md §2.5), in [NilayaFont]. Colour is applied by [NText], not here. Letter spacing 0. */
object NilayaType {
    private fun t(size: Int, line: Int, weight: FontWeight = FontWeight.Normal) =
        TextStyle(fontFamily = NilayaFont, fontSize = size.sp, lineHeight = line.sp, fontWeight = weight, letterSpacing = 0.sp)

    /** displayCall: the caller's name on call screens. */
    val display = t(32, 40, FontWeight.Medium)
    /** headline: top-level titles (Chats, Settings, Lock levels). */
    val headline = t(24, 32, FontWeight.Medium)
    /** Onboarding titles. */
    val headlineLarge = t(28, 36, FontWeight.Medium)
    /** titleLarge: sheet and dialog titles, empty-state titles. */
    val title = t(22, 28, FontWeight.Medium)
    /** titleMedium: the app bar's title in a chat and on sub-screens. */
    val heading = t(17, 24, FontWeight.Medium)
    /** bodyLarge: bubbles, list primary text, fields. */
    val bodyLarge = t(16, 22)
    val bodyLargeStrong = t(16, 22, FontWeight.Medium)
    /** bodyMedium: previews, secondary lines, sheet body. */
    val body = t(14, 20)
    val bodyStrong = t(14, 20, FontWeight.Medium)
    /** labelLarge: buttons. */
    val button = t(15, 20, FontWeight.Medium)
    /** Section headers and field labels. */
    val section = t(14, 20, FontWeight.Medium)
    /** labelMedium: pills, chips, badges, sender names. */
    val label = t(12, 16, FontWeight.Medium)
    /** bodySmall: times, meta, helper text. */
    val meta = t(12, 16)
}

/**
 * Wraps an app in Nilaya's colours, following the phone's light or dark setting, and gives Compose's own defaults
 * Nilaya's look: the press feedback ([NilayaPress]), text selection handles and highlight in the accent (Compose's
 * default is a blue of its own), and the accent's soft tint for fields a password manager fills (default: yellow).
 */
@Composable
fun NilayaTheme(dark: Boolean = isSystemInDarkTheme(), content: @Composable () -> Unit) {
    val colors = if (dark) NilayaTokens.Dark else NilayaTokens.Light
    val selection = remember(colors) { TextSelectionColors(handleColor = colors.accent, backgroundColor = colors.accent.copy(alpha = 0.35f)) }
    CompositionLocalProvider(
        LocalNilayaColors provides colors,
        LocalIndication provides NilayaPress,
        LocalTextSelectionColors provides selection,
        LocalAutofillHighlightColor provides colors.accentSoft,
        content = content,
    )
}
