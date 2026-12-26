package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NRadio
import com.amolven.nilaya.ui.NSkeleton
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay

/*
 * The protocol picker (mobile-design SPEC §3 "Protocol picker", §4.3): for an address on another domain, which chat
 * service to reach it with, each with the lock that choice gives. The UI and its states only: what a domain runs, and
 * which of those your account may use, comes from your server through [ReachLookup], a seam for an API that doesn't
 * exist yet (planned as `GET /v1/lookup`). Nothing here guesses it.
 */

/** A chat service an address might be reached with, in the order the picker lists them. */
enum class ChatProtocol(val label: String) { Hfcp("HFCP"), Xmpp("XMPP"), Matrix("Matrix") }

/** One way to reach the address, as your server reports it. */
data class ReachOption(
    val protocol: ChatProtocol,
    /** What choosing it means, in one line: "Through your server's XMPP gateway. Some features won't work." */
    val meaning: String,
    /** The lock a chat this way gets (null when [unavailable]). */
    val level: ConvLevel? = null,
    /** The pill's words when they aren't the level's own: "Unverified server" for an unpaired HFCP server. */
    val levelLabel: String? = null,
    /** Why it can't be used, or null: "No Matrix account set up for you". */
    val unavailable: String? = null,
) {
    val available: Boolean get() = unavailable == null
}

/** What your server found for an address. */
data class Reach(
    val address: String,
    /** Who it is, when the server knows: "Dave · Charlie's house". */
    val who: String? = null,
    /** One line about the domain: "example.com runs more than one chat service". */
    val summary: String,
    val options: List<ReachOption>,
    /** For a paired server, why only HFCP is offered ("You paired with … on 2 December, …"); null otherwise. */
    val paired: String? = null,
    /** A line under the options: "Pair with example.com to make HFCP chats Secure. …". */
    val footnote: String? = null,
    /** On a child's account (§6.13): someone new, so the guardians have to say yes first; in the server's words. */
    val approval: String? = null,
)

/**
 * The seam for the reach lookup: your server answers what [address]'s domain runs and which protocols your account
 * may use there. Throws when the server can't answer (the error state). The real one will call the server's lookup
 * API once it exists; [PreviewReach] is fake data for renders.
 */
fun interface ReachLookup {
    suspend fun lookup(address: String): Reach
}

/** The picker's states, in the design's names. */
sealed interface PickerState {
    val address: String
    data class Lookup(override val address: String) : PickerState
    data class Found(override val address: String, val reach: Reach) : PickerState
    data class Failed(override val address: String, val message: String) : PickerState
}

/** The domain of an address on another server, or null for a bare name or your own domain. */
fun otherDomain(input: String, own: String?): String? {
    val t = input.trim()
    val at = t.lastIndexOf('@')
    if (at <= 0 || at == t.lastIndex) return null
    val domain = t.substring(at + 1).lowercase()
    if ('.' !in domain || domain.any { it.isWhitespace() }) return null
    return domain.takeIf { it != own?.lowercase() }
}

/** Looks [address] up 400 ms after the last keystroke (§3); [attempt] bumps to try again. */
@Composable
fun rememberReach(lookup: ReachLookup, address: String, attempt: Int): PickerState {
    var state by remember { mutableStateOf<PickerState>(PickerState.Lookup(address)) }
    LaunchedEffect(address, attempt) {
        state = PickerState.Lookup(address)
        delay(400)
        state = try {
            PickerState.Found(address, lookup.lookup(address))
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            PickerState.Failed(address, e.message ?: "Your server didn't answer.")
        }
    }
    return if (state.address == address) state else PickerState.Lookup(address)
}

/**
 * The picker under the address field: checking, the choice (radio cards), a paired server's single answer, one
 * option, none, or an error with Try again. [onStart] gets the chosen protocol. [adding]: adding someone to a group,
 * so the button says "Add to group".
 */
@Composable
fun ProtocolPicker(state: PickerState, onStart: (ChatProtocol) -> Unit, onRetry: () -> Unit, modifier: Modifier = Modifier, adding: Boolean = false) {
    val c = Nilaya.colors
    val domain = state.address.substringAfterLast('@')
    Column(modifier = modifier.fillMaxWidth()) {
        Column(modifier = Modifier.weight(1f).padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            when (state) {
                is PickerState.Lookup -> {
                    Row(
                        modifier = Modifier.padding(vertical = 8.dp).semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(14.dp),
                    ) {
                        Box(modifier = Modifier.size(24.dp).clip(CircleShape).border(3.dp, c.border, CircleShape))
                        Column {
                            NText("Checking $domain…", style = Nilaya.type.bodyLarge)
                            NText("Asking your server what $domain runs", style = Nilaya.type.body, color = c.muted)
                        }
                    }
                    repeat(3) { NSkeletonCard() }
                }
                is PickerState.Failed -> Notice(NIcons.CloudOff, "Couldn't check $domain", c.errorContainer, c.danger) {
                    NText(state.message, style = Nilaya.type.body, color = c.fg)
                    NButton("Try again", onClick = onRetry, style = NButtonStyle.Secondary, icon = NIcons.Refresh, compact = true)
                }
                is PickerState.Found -> Found(state.reach, onStart, if (adding) "Add to group" else "Start chat")
            }
        }
    }
}

@Composable
private fun NSkeletonCard() {
    Row(
        modifier = Modifier.fillMaxWidth().height(88.dp).clip(RoundedCornerShape(16.dp)).border(1.dp, Nilaya.colors.border, RoundedCornerShape(16.dp))
            .padding(16.dp),
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        NSkeleton(Modifier.size(20.dp), circle = true)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            NSkeleton(Modifier.size(80.dp, 12.dp))
            NSkeleton(Modifier.size(180.dp, 10.dp))
            NSkeleton(Modifier.size(120.dp, 10.dp))
        }
    }
}

@Composable
private fun androidx.compose.foundation.layout.ColumnScope.Found(reach: Reach, onStart: (ChatProtocol) -> Unit, action: String) {
    val c = Nilaya.colors
    val usable = reach.options.filter { it.available }
    val name = reach.who?.substringBefore(" ·")?.ifBlank { null } ?: reach.address.substringBefore('@').replaceFirstChar { it.uppercase() }
    if (usable.isEmpty() && reach.paired == null) {
        Notice(NIcons.Block, "Can't reach ${reach.address}", c.surface2, c.muted) {
            NText(reach.summary, style = Nilaya.type.body, color = c.muted)
            reach.options.forEach { o -> NText("${o.protocol.label}: ${o.unavailable.orEmpty().replaceFirstChar { it.lowercase() }}", style = Nilaya.type.body) }
        }
        reach.footnote?.let { NText(it, style = Nilaya.type.meta, color = c.muted, modifier = Modifier.padding(horizontal = 4.dp)) }
        return
    }
    // Who it is.
    Row(modifier = Modifier.padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        PersonAvatar(name, null, null, size = 48.dp, key = name)
        Column {
            NText(reach.address, style = Nilaya.type.bodyLargeStrong, maxLines = 1)
            NText(reach.who ?: reach.summary, style = Nilaya.type.body, color = c.muted)
        }
    }
    var picked by remember(reach) { mutableIntStateOf(reach.options.indexOfFirst { it.available && it.protocol == ChatProtocol.Hfcp }) }
    when {
        reach.paired != null -> {
            val hfcp = reach.options.firstOrNull { it.protocol == ChatProtocol.Hfcp }
            OptionCard(
                ReachOption(ChatProtocol.Hfcp, reach.paired, hfcp?.level ?: ConvLevel.Secure, hfcp?.levelLabel),
                title = "Paired server: HFCP only", selected = null, icon = (hfcp?.level ?: ConvLevel.Secure),
            )
            picked = reach.options.indexOfFirst { it.protocol == ChatProtocol.Hfcp }.coerceAtLeast(0)
        }
        usable.size == 1 -> {
            val only = usable[0]
            OptionCard(only, title = only.protocol.label, selected = null, icon = only.level)
            reach.options.filter { !it.available }.forEach { o ->
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(horizontal = 4.dp)) {
                    NIcon(NIcons.Block, tint = c.muted, size = 16.dp)
                    NText("${o.protocol.label}: ${o.unavailable}", style = Nilaya.type.body, color = c.muted)
                }
            }
            picked = reach.options.indexOf(only)
        }
        else -> {
            NText("Talk to $name using", style = Nilaya.type.label, color = c.muted, modifier = Modifier.padding(top = 2.dp))
            Column(modifier = Modifier.selectableGroup(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                reach.options.forEachIndexed { i, o ->
                    OptionCard(o, title = o.protocol.label, selected = i == picked, recommended = o.protocol == ChatProtocol.Hfcp && o.available, onClick = { picked = i })
                }
            }
        }
    }
    reach.footnote?.let { NText(it, style = Nilaya.type.meta, color = c.muted, modifier = Modifier.padding(horizontal = 4.dp, vertical = 4.dp)) }
    androidx.compose.foundation.layout.Spacer(Modifier.weight(1f))
    val choice = reach.options.getOrNull(picked)
    NButton(
        when {
            reach.paired != null || choice == null -> action
            else -> "$action with ${choice.protocol.label}"
        },
        onClick = { choice?.let { onStart(it.protocol) } }, enabled = choice?.available == true,
        modifier = Modifier.fillMaxWidth().padding(bottom = 16.dp),
    )
}

/**
 * An option card (§3): radius 16, a radio (or the level's dot when there is nothing to choose), the name with an
 * optional "Recommended" tag, the meaning, and the lock pill; or, unavailable, at 62% with the reason.
 */
@Composable
private fun OptionCard(
    o: ReachOption,
    title: String,
    selected: Boolean?,
    recommended: Boolean = false,
    icon: ConvLevel? = null,
    onClick: () -> Unit = {},
) {
    val c = Nilaya.colors
    val on = selected == true
    val shape = RoundedCornerShape(16.dp)
    Row(
        modifier = Modifier.fillMaxWidth().alpha(if (o.available) 1f else 0.62f).clip(shape)
            .background(if (on) c.accentSoft else c.surface)
            .border(if (on) 2.dp else 1.dp, if (on) c.accent else c.border, shape)
            .then(if (selected != null) Modifier.selectable(on, enabled = o.available, role = Role.RadioButton, onClick = onClick) else Modifier)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        if (selected != null) NRadio(on, dashed = !o.available, modifier = Modifier.padding(top = 2.dp))
        else if (icon != null) ConvLevelDot(icon, 32.dp)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                NText(title, style = Nilaya.type.bodyLargeStrong, color = if (on) c.onAccentSoft else c.fg)
                if (recommended) NTag("Recommended", bg = c.accent, fg = c.accentFg)
            }
            NText(o.meaning, style = Nilaya.type.body, color = if (on) c.onAccentSoft else c.muted)
            if (o.unavailable != null) {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    NIcon(NIcons.Block, tint = c.fg, size = 16.dp)
                    NText(o.unavailable, style = Nilaya.type.body)
                }
            } else if (o.level != null) {
                ConvLevelPill(o.level, label = o.levelLabel ?: o.level.label)
            }
        }
    }
}

/** A notice card for none and error: an icon, a title, then [content]. */
@Composable
private fun Notice(icon: NIcons, title: String, bg: androidx.compose.ui.graphics.Color, tint: androidx.compose.ui.graphics.Color, content: @Composable () -> Unit) {
    Row(
        modifier = Modifier.fillMaxWidth().padding(top = 8.dp).clip(RoundedCornerShape(16.dp)).background(bg).padding(16.dp),
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        NIcon(icon, tint = tint, size = 22.dp)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            NText(title, style = Nilaya.type.bodyLargeStrong)
            content()
        }
    }
}

/**
 * Fake answers for renders and previews, one per state in the design: example.com (a choice), charlie.example
 * (paired), jabber.org (XMPP only), example.net (nothing), and anything with "timeout" (an error).
 */
object PreviewReach : ReachLookup {
    override suspend fun lookup(address: String): Reach {
        val domain = address.substringAfterLast('@')
        return when {
            "timeout" in domain || domain == "example.org" -> throw IllegalStateException("Your server didn't get an answer in time. Nothing was sent to $domain.")
            domain == "charlie.example" -> Reach(
                address, who = "Dave · Charlie's house", summary = "",
                options = listOf(ReachOption(ChatProtocol.Hfcp, "", ConvLevel.Secure)),
                paired = "You paired with chat.charlie.example on 2 December, so Chat always uses HFCP here. Other protocols aren't offered for a paired server.",
            )
            domain == "jabber.org" -> Reach(
                address, summary = "jabber.org offers one chat service",
                options = listOf(
                    ReachOption(ChatProtocol.Hfcp, "", unavailable = "jabber.org doesn't run an HFCP server"),
                    ReachOption(ChatProtocol.Xmpp, "Through your server's XMPP gateway. Deleting for everyone, disappearing messages and calls won't work.", ConvLevel.Platform),
                    ReachOption(ChatProtocol.Matrix, "", unavailable = "jabber.org doesn't run Matrix"),
                ),
            )
            domain == "example.net" -> Reach(
                address, summary = "example.net doesn't run a chat service your server can talk to.",
                options = listOf(
                    ReachOption(ChatProtocol.Hfcp, "", unavailable = "No HFCP server found"),
                    ReachOption(ChatProtocol.Xmpp, "", unavailable = "Your server doesn't federate over XMPP"),
                    ReachOption(ChatProtocol.Matrix, "", unavailable = "No Matrix account set up for you"),
                ),
                footnote = "Check the address with Dave, or ask your server's admin to turn on XMPP or Matrix.",
            )
            else -> Reach(
                address, summary = "$domain runs more than one chat service",
                options = listOf(
                    ReachOption(ChatProtocol.Hfcp, "Same kind of server as yours. Calls, edits and disappearing messages all work.", ConvLevel.Platform, "Unverified server"),
                    ReachOption(ChatProtocol.Xmpp, "Through your server's XMPP gateway. Some features won't work.", ConvLevel.Platform),
                    ReachOption(ChatProtocol.Matrix, "Through your owner's Matrix server.", unavailable = "No Matrix account set up for you"),
                ),
                footnote = "Pair with $domain to make HFCP chats Secure. Your server's admin can do this in Federation.",
            )
        }
    }
}
