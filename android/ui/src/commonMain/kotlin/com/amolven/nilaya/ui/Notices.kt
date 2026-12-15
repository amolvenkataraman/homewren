package com.amolven.nilaya.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay

/**
 * Short notes from the app ("Couldn't react: …"), in Nilaya's look instead of the platform's toast (on Android 12+ a
 * grey system pill with the launcher icon). [show] from anywhere; [NNoticeHost] draws the latest for a few seconds.
 */
object NNotices {
    internal class Notice(val text: String)

    internal var current by mutableStateOf<Notice?>(null)

    fun show(text: String) {
        current = Notice(text)
    }
}

/** Where notes appear: put it once over the app, at the bottom, above the composer and the navigation bar. */
@Composable
fun NNoticeHost(modifier: Modifier = Modifier) {
    val notice = NNotices.current
    var shown by remember { mutableStateOf<NNotices.Notice?>(null) }
    if (notice != null) shown = notice
    LaunchedEffect(notice) {
        if (notice != null) {
            delay(3_500)
            if (NNotices.current === notice) NNotices.current = null
        }
    }
    val c = Nilaya.colors
    AnimatedVisibility(visible = notice != null, modifier = modifier, enter = fadeIn() + slideInVertically { it / 2 }, exit = fadeOut()) {
        Box(
            modifier = Modifier.padding(horizontal = 24.dp).widthIn(max = 480.dp).clip(RoundedCornerShape(20.dp)).background(c.fg)
                .padding(horizontal = 16.dp, vertical = 10.dp)
                .semantics { liveRegion = LiveRegionMode.Polite },
        ) { NText(shown?.text.orEmpty(), style = Nilaya.type.body, color = c.bg) }
    }
}
