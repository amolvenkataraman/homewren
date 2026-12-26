package com.amolven.nilaya.ui

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.Row
import androidx.compose.ui.Alignment
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.Modifier
import androidx.compose.ui.autofill.ContentType
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.contentType
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp

/**
 * A text field (§3 TextField), one line or, with [lines], a box that many lines high that grows: its label above (14 sp medium), a 56 dp box with radius 12 and a 1 dp ol
 * border on sf (2 dp accent when focused, 2 dp err with [error]), an optional 20 dp [icon] at the start and
 * [trailing] content at the end, and [helper] text below (the [error] text in err with an info icon instead).
 * [imeAction] and [onSubmit] give the keyboard's action key a meaning ("Next", "Go", "Search"). [contentType]
 * tells autofill (password managers, one-time codes) what the field holds. A [password] field gets a show/hide
 * button.
 */
@Composable
fun NTextField(
    value: String,
    onValueChange: (String) -> Unit,
    label: String?,
    modifier: Modifier = Modifier,
    password: Boolean = false,
    keyboardType: KeyboardType = KeyboardType.Text,
    imeAction: ImeAction = ImeAction.Default,
    onSubmit: (() -> Unit)? = null,
    enabled: Boolean = true,
    contentType: ContentType? = null,
    placeholder: String? = null,
    icon: NIcons? = null,
    helper: String? = null,
    error: String? = null,
    trailing: (@Composable () -> Unit)? = null,
    textStyle: TextStyle = Nilaya.type.bodyLarge,
    lines: Int = 1,
) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(12.dp)
    val interaction = remember { MutableInteractionSource() }
    val focused by interaction.collectIsFocusedAsState()
    var shown by remember { mutableStateOf(false) }
    val borderColor = when {
        error != null -> c.danger
        focused -> c.accent
        else -> c.borderStrong
    }
    val borderWidth = if (error != null || focused) 2.dp else 1.dp
    Column(modifier = modifier.alpha(if (enabled) 1f else 0.6f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (label != null) NText(label, style = Nilaya.type.section, color = c.fg, maxLines = 2)
        BasicTextField(
            value = value,
            onValueChange = onValueChange,
            enabled = enabled,
            singleLine = lines == 1,
            minLines = lines,
            maxLines = if (lines == 1) 1 else 8,
            textStyle = textStyle.copy(color = c.fg, fontFamily = textStyle.fontFamily ?: NilayaFont),
            cursorBrush = SolidColor(c.accent),
            interactionSource = interaction,
            visualTransformation = if (password && !shown) PasswordVisualTransformation() else VisualTransformation.None,
            keyboardOptions = KeyboardOptions(
                keyboardType = if (password) KeyboardType.Password else keyboardType,
                imeAction = imeAction,
                capitalization = if (lines > 1) KeyboardCapitalization.Sentences else KeyboardCapitalization.Unspecified,
                autoCorrectEnabled = !password && keyboardType == KeyboardType.Text,
            ),
            keyboardActions = if (onSubmit != null) KeyboardActions(onAny = { onSubmit() }) else KeyboardActions.Default,
            modifier = Modifier
                .then(contentType?.let { type -> Modifier.semantics { this.contentType = type } } ?: Modifier)
                .fillMaxWidth(),
            decorationBox = { field ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = 56.dp)
                        .clip(shape)
                        .background(c.surface)
                        .border(borderWidth, borderColor, shape)
                        .padding(start = 16.dp, end = if (trailing != null || password) 4.dp else 16.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    if (icon != null) NIcon(icon, tint = c.muted, size = 20.dp)
                    Box(modifier = Modifier.weight(1f).padding(vertical = 14.dp)) {
                        if (value.isEmpty() && placeholder != null) NText(placeholder, style = textStyle, color = c.muted, maxLines = lines)
                        field()
                    }
                    if (password) {
                        NIconButton(NIcons.Eye, if (shown) "Hide password" else "Show password", { shown = !shown }, tint = c.muted, iconSize = 20.dp)
                    }
                    trailing?.invoke()
                }
            },
        )
        when {
            error != null -> Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                NIcon(NIcons.Info, tint = c.danger, size = 16.dp)
                NMeta(error, color = c.danger)
            }
            helper != null -> NMeta(helper)
        }
    }
}
