package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.sp
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya

/**
 * The server can't be used the way it is reached: an untrusted third party is in the path (spec §5.4) or the
 * connection isn't encrypted. This blocks the app; nothing is sent until it is fixed or the person picks another
 * server. Drawn as §4.1 ob-refused: a 64 dp red lock, "Not secure" in red, the lead, a card of reasons, the code.
 */
@Composable
fun RefusedScreen(chat: ChatHost, message: String, onSignOut: () -> Unit) {
    val c = Nilaya.colors
    val host = chat.host ?: "This server"
    val third = chat.refusalThirdParty
    Column(
        modifier = Modifier.fillMaxSize().safeDrawingPadding().padding(start = 24.dp, end = 24.dp, top = 72.dp, bottom = 16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Column(
            modifier = Modifier.widthIn(max = 480.dp).fillMaxWidth().weight(1f).verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            ConvLevelDot(com.amolven.homewren.core.net.ConvLevel.Compromised, 64.dp)
            NText(
                "Not secure", style = Nilaya.type.headlineLarge.copy(fontSize = 28.sp, lineHeight = 34.sp), color = c.danger,
                modifier = Modifier.semantics { heading(); liveRegion = LiveRegionMode.Assertive },
            )
            BasicText(
                buildAnnotatedString {
                    withStyle(SpanStyle(fontWeight = FontWeight.Medium)) { append(host) }
                    append(
                        if (third) " is an untrusted third-party server. Chat can't keep you safe there, so it won't connect."
                        else " isn't encrypted. Anyone on the network in between could read or change what's sent, so Chat won't connect.",
                    )
                },
                style = Nilaya.type.bodyLarge.copy(color = c.fg),
            )
            Column(
                modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(c.surface)
                    .border(1.dp, c.border, RoundedCornerShape(16.dp)).padding(horizontal = 16.dp, vertical = 16.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                if (third) {
                    Reason(NIcons.LkSecure, "Encryption only protects you when you control both ends. Here one end is a server you don't control.")
                    Reason(NIcons.Eye, "Whatever passes through it may be read or changed.")
                    Reason(NIcons.Server, "Use a server you run yourself, or ask whoever runs yours.")
                } else {
                    Reason(NIcons.Eye, "Passwords and messages would cross the network as plain text.")
                    Reason(NIcons.Server, "Test mode is only for trying things out. Use the server's https address, or ask whoever runs it.")
                }
            }
            if (message.isNotBlank()) NText(message, style = Nilaya.type.body, color = c.muted)
        }
        Column(modifier = Modifier.widthIn(max = 480.dp).fillMaxWidth().padding(top = 16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            NButton("Try again", onClick = { chat.retryAfterRefusal() }, modifier = Modifier.fillMaxWidth())
            NButton("Use a different server", onClick = onSignOut, modifier = Modifier.fillMaxWidth(), style = NButtonStyle.Secondary)
        }
    }
}

@Composable
private fun Reason(icon: NIcons, text: String) {
    Row(horizontalArrangement = Arrangement.spacedBy(16.dp), verticalAlignment = Alignment.CenterVertically) {
        NIcon(icon, tint = Nilaya.colors.muted, size = 20.dp)
        NText(text, style = Nilaya.type.body, modifier = Modifier.weight(1f))
    }
}

/** "Third parties refused · list 2026-12-14.2 · 190 refused, 66 warned about (2 from this server)", for Account too. */
fun thirdPartiesLine(list: ThirdPartyList): String {
    val extra = list.extra.takeIf { it > 0 }?.let { " ($it from this server)" }.orEmpty()
    return "Third parties refused · list ${list.version} · ${list.refusedCount} refused, ${list.size - list.refusedCount} warned about$extra"
}
