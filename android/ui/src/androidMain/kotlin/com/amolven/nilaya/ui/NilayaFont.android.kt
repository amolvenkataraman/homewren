package com.amolven.nilaya.ui

import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight

/**
 * Roboto, bundled (res/font: AOSP's Roboto 2.138, Apache-2.0): the same faces on every phone, whatever its maker or
 * ROM sets as the system font, and the same ones the on-computer renders use. Three weights; SemiBold resolves to
 * Bold on the phone and in the renders alike.
 */
actual val NilayaFont: FontFamily? = FontFamily(
    Font(R.font.roboto_regular, FontWeight.Normal),
    Font(R.font.roboto_medium, FontWeight.Medium),
    Font(R.font.roboto_bold, FontWeight.Bold),
)
