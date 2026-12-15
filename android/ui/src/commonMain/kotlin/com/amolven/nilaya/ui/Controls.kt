package com.amolven.nilaya.ui

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.unit.dp

/** A switch (§3 Selection controls): 52 × 32, a 2 dp ol outline; on, the accent track with a 24 dp onac thumb. */
@Composable
fun NSwitch(checked: Boolean, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    val track by animateColorAsState(if (checked) c.accent else c.surface3, label = "track")
    Box(
        modifier = modifier.size(width = 52.dp, height = 32.dp).clip(CircleShape).background(track)
            .border(2.dp, if (checked) c.accent else c.borderStrong, CircleShape),
        contentAlignment = Alignment.CenterStart,
    ) {
        val d = if (checked) 24.dp else 16.dp
        Box(
            Modifier.offset(x = if (checked) 24.dp else 6.dp).size(d).clip(CircleShape)
                .background(if (checked) c.accentFg else c.borderStrong),
        )
    }
}

/** A radio button, 20 dp. [dashed] for a choice that can't be made (drawn as a faint ring). */
@Composable
fun NRadio(selected: Boolean, modifier: Modifier = Modifier, dashed: Boolean = false) {
    val c = Nilaya.colors
    Box(
        modifier = modifier.size(20.dp).clip(CircleShape)
            .border(2.dp, if (selected) c.accent else if (dashed) c.border else c.borderStrong, CircleShape),
        contentAlignment = Alignment.Center,
    ) { if (selected) Box(Modifier.size(10.dp).clip(CircleShape).background(c.accent)) }
}

/** A checkbox, 20 dp, radius 4: the accent with an onac check when on. */
@Composable
fun NCheckbox(checked: Boolean, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(4.dp)
    Box(
        modifier = modifier.size(20.dp).clip(shape).background(if (checked) c.accent else Color.Transparent)
            .border(2.dp, if (checked) c.accent else c.borderStrong, shape),
        contentAlignment = Alignment.Center,
    ) { if (checked) NIcon(NIcons.Check, tint = c.accentFg, size = 16.dp, stroke = 2.6f) }
}

/** A small tag ("This one", "Owner", "Recommended", "Strong"): labelMedium, radius 8, padding 2/8. */
@Composable
fun NTag(text: String, modifier: Modifier = Modifier, bg: Color = Nilaya.colors.surface2, fg: Color = Nilaya.colors.muted) {
    Box(modifier.clip(RoundedCornerShape(8.dp)).background(bg).padding(horizontal = 8.dp, vertical = 2.dp)) {
        NText(text, style = Nilaya.type.label, color = fg, maxLines = 1)
    }
}

/** A count badge (§3 ChatRow): at least 20 × 20, radius 10, the accent; "99+" above 99. */
@Composable
fun NBadge(count: Int, modifier: Modifier = Modifier) {
    val c = Nilaya.colors
    Box(
        modifier.defaultMinSize(minWidth = 20.dp, minHeight = 20.dp).clip(RoundedCornerShape(10.dp)).background(c.accent)
            .padding(horizontal = 6.dp),
        contentAlignment = Alignment.Center,
    ) { NText(if (count > 99) "99+" else count.toString(), style = Nilaya.type.label, color = c.accentFg, maxLines = 1) }
}

/**
 * A lock pill (§3 LockPill): the level's colours, icon and words. 24 dp tall (32 dp [large]); a button when
 * [onClick] is given, read as "Lock: {label}. Show details".
 */
@Composable
fun NLockPill(
    tone: NLockTone,
    label: String,
    icon: NIcons,
    modifier: Modifier = Modifier,
    large: Boolean = false,
    onClick: (() -> Unit)? = null,
) {
    val dark = Nilaya.colors.dark
    val bg by animateColorAsState(tone.bg(dark), tween(200), label = "lockBg")
    val fg by animateColorAsState(tone.fg(dark), tween(200), label = "lockFg")
    Row(
        modifier = modifier
            .defaultMinSize(minHeight = if (large) 32.dp else 24.dp)
            .clip(RoundedCornerShape(50))
            .background(bg)
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClickLabel = "Show details", onClick = onClick) else Modifier)
            .semantics(mergeDescendants = true) { contentDescription = if (onClick != null) "Lock: $label. Show details" else "Lock: $label" }
            .padding(start = if (large) 10.dp else 7.dp, end = if (large) 14.dp else 10.dp, top = 2.dp, bottom = 2.dp),
        horizontalArrangement = Arrangement.spacedBy(if (large) 6.dp else 5.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        NIcon(icon, tint = fg, size = if (large) 18.dp else 14.dp, stroke = 2f)
        NText(label, style = if (large) Nilaya.type.bodyStrong else Nilaya.type.label, color = fg, maxLines = 1)
    }
}

/** A lock dot (§3 LockDot): a circle in the level's colour with its icon at 55% of the size. */
@Composable
fun NLockDot(tone: NLockTone, icon: NIcons, modifier: Modifier = Modifier, size: Dp = 40.dp, description: String? = null) {
    val dark = Nilaya.colors.dark
    Box(
        modifier = modifier.size(size).clip(CircleShape).background(tone.bg(dark))
            .then(if (description != null) Modifier.semantics { contentDescription = description } else Modifier),
        contentAlignment = Alignment.Center,
    ) { NIcon(icon, tint = tone.fg(dark), size = size * 0.55f, stroke = 2f) }
}

/** A network chip (§3 NetworkChip): 22 dp, sf2, fg2 text, a 12 dp globe (or server) icon: "XMPP · jabber.org". */
@Composable
fun NNetworkChip(text: String, modifier: Modifier = Modifier, icon: NIcons = NIcons.Globe) {
    val c = Nilaya.colors
    Row(
        modifier = modifier.defaultMinSize(minHeight = 22.dp).clip(RoundedCornerShape(50)).background(c.surface2)
            .padding(start = 6.dp, end = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        NIcon(icon, tint = c.muted, size = 12.dp)
        NText(text, style = Nilaya.type.label, color = c.muted, maxLines = 1)
    }
}

/**
 * The search field (§3 SearchField): a 48 dp pill on sf2, a 22 dp search icon, the placeholder in bodyLarge fg2.
 * Without [onValueChange] it is a button ([onClick]) that opens the search screen; with it, a field with a clear
 * button once there is text.
 */
@Composable
fun NSearchField(
    value: String,
    placeholder: String,
    modifier: Modifier = Modifier,
    onValueChange: ((String) -> Unit)? = null,
    onClick: (() -> Unit)? = null,
    focusRequester: FocusRequester? = null,
    outlined: Boolean = false,
) {
    val c = Nilaya.colors
    val shape = RoundedCornerShape(50)
    Row(
        modifier = modifier.fillMaxWidth().defaultMinSize(minHeight = 48.dp).clip(shape)
            .background(if (outlined) c.surface else c.surface2)
            .then(if (outlined) Modifier.border(2.dp, c.accent, shape) else Modifier)
            .then(if (onValueChange == null && onClick != null) Modifier.clickable(role = Role.Button, onClickLabel = placeholder, onClick = onClick) else Modifier)
            .padding(start = 16.dp, end = if (value.isNotEmpty()) 4.dp else 16.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        NIcon(NIcons.Search, tint = c.muted, size = 22.dp)
        Box(Modifier.weight(1f).padding(vertical = 12.dp)) {
            if (value.isEmpty()) NText(placeholder, style = Nilaya.type.bodyLarge, color = c.muted, maxLines = 1)
            if (onValueChange != null) {
                // Text set from outside (a hint that types "matrix/") puts the cursor at its end, so typing goes on
                // after it; the String overload would keep it where it was.
                var held by androidx.compose.runtime.remember { androidx.compose.runtime.mutableStateOf(androidx.compose.ui.text.input.TextFieldValue(value, androidx.compose.ui.text.TextRange(value.length))) }
                val shown = if (held.text == value) held else androidx.compose.ui.text.input.TextFieldValue(value, androidx.compose.ui.text.TextRange(value.length))
                BasicTextField(
                    value = shown,
                    onValueChange = { v ->
                        held = v
                        if (v.text != value) onValueChange(v.text)
                    },
                    singleLine = true,
                    textStyle = Nilaya.type.bodyLarge.copy(color = c.fg),
                    cursorBrush = SolidColor(c.accent),
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                    keyboardActions = KeyboardActions.Default,
                    modifier = Modifier.fillMaxWidth().then(focusRequester?.let { Modifier.focusRequester(it) } ?: Modifier)
                        .semantics { contentDescription = placeholder },
                )
            }
        }
        if (onValueChange != null && value.isNotEmpty()) NIconButton(NIcons.Close, "Clear", { onValueChange("") }, tint = c.muted, iconSize = 22.dp)
    }
}

/** A skeleton block (§3 Skeleton): sf2 (dark) / #DDE3E9 (light), radius 8, pulsing 1.0 → 0.6 over 1.2 s. */
@Composable
fun NSkeleton(modifier: Modifier = Modifier, circle: Boolean = false) {
    val shape = if (circle) CircleShape else RoundedCornerShape(8.dp)
    if (LocalReduceMotion.current) {
        Box(modifier.clip(shape).background(Nilaya.colors.skeleton))
        return
    }
    val t = rememberInfiniteTransition(label = "skeleton")
    val a by t.animateFloat(1f, 0.6f, infiniteRepeatable(tween(600), RepeatMode.Reverse), label = "pulse")
    Box(modifier.alpha(a).clip(shape).background(Nilaya.colors.skeleton))
}

/**
 * Reduce motion (§5 Motion): the system's "Remove animations", or the app's own switch. With it, no pulse, bounce or
 * slide; skeletons and typing dots hold still.
 */
val LocalReduceMotion = androidx.compose.runtime.staticCompositionLocalOf { false }

/** A row that toggles its [NSwitch] on a tap anywhere (§3 ListItem): read as a switch with its state. */
@Composable
fun NSwitchRow(
    title: String,
    checked: Boolean,
    onChange: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
    meta: String? = null,
    icon: NIcons? = null,
    enabled: Boolean = true,
) {
    NListRow(
        title = title,
        meta = meta,
        icon = icon,
        enabled = enabled,
        modifier = modifier,
        onClick = { onChange(!checked) },
        trailing = { NSwitch(checked) },
    )
}

/**
 * The network badge (chat marks, SPEC §3): a neutral disc on the bottom-end corner of an avatar (or the top-end of the
 * send button) with a network glyph, or a count of the people on other networks for a group. No hue: the lock carries
 * colour. [ring] is the colour behind it, drawn as a 2 dp ring so the disc stands off the avatar.
 */
@Composable
fun NNetworkBadge(
    icon: NIcons?,
    modifier: Modifier = Modifier,
    count: Int = 0,
    size: Dp = 20.dp,
    ring: Color = Nilaya.colors.bg,
    description: String? = null,
) {
    val c = Nilaya.colors
    val disc = if (c.dark) c.surface3 else c.sheet
    Box(
        modifier = modifier.size(size).clip(CircleShape).background(ring).padding(2.dp).clip(CircleShape).background(disc)
            .then(if (description != null) Modifier.semantics { contentDescription = description } else Modifier),
        contentAlignment = Alignment.Center,
    ) {
        if (count > 0) {
            NText(
                count.toString(), color = c.fg, maxLines = 1,
                style = Nilaya.type.label.copy(fontSize = (size.value * 0.48f).sp / androidx.compose.ui.platform.LocalDensity.current.fontScale, lineHeight = (size.value * 0.5f).sp / androidx.compose.ui.platform.LocalDensity.current.fontScale, fontWeight = androidx.compose.ui.text.font.FontWeight.Bold),
            )
        } else if (icon != null) {
            NIcon(icon, tint = c.fg, size = size * 0.62f, stroke = 2.2f)
        }
    }
}
