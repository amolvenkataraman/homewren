package com.amolven.nilaya.ui

import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics

/** Text in Nilaya's type scale and colours. Sizes are in sp, so text follows the phone's font size. */
@Composable
fun NText(
    text: String,
    modifier: Modifier = Modifier,
    style: TextStyle = Nilaya.type.body,
    color: Color = Nilaya.colors.fg,
    maxLines: Int = Int.MAX_VALUE,
) {
    BasicText(
        text = text,
        modifier = modifier,
        style = style.copy(color = color, fontFamily = style.fontFamily ?: NilayaFont),
        maxLines = maxLines,
        overflow = TextOverflow.Ellipsis,
    )
}

/** A heading over a group of rows or controls (§3 SectionHeader): 14 sp medium in the accent, sentence case. */
@Composable
fun NSectionLabel(text: String, modifier: Modifier = Modifier) {
    NText(text, modifier = modifier.semantics { heading() }, style = Nilaya.type.section, color = Nilaya.colors.accent, maxLines = 2)
}

/** Secondary text: a hint, a count, a time. */
@Composable
fun NMeta(text: String, modifier: Modifier = Modifier, color: Color = Nilaya.colors.muted, maxLines: Int = Int.MAX_VALUE) {
    NText(text, modifier = modifier, style = Nilaya.type.meta, color = color, maxLines = maxLines)
}
