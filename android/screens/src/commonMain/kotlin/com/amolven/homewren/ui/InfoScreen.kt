package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.NRadio
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NChevron
import com.amolven.nilaya.ui.NBanner
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.alpha
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.clickable
import androidx.compose.foundation.background
import com.amolven.homewren.core.api.Feature
import com.amolven.homewren.core.api.Member
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.external
import com.amolven.homewren.core.api.has
import com.amolven.homewren.core.api.memberNetwork
import com.amolven.homewren.core.api.userMessage
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/**
 * A conversation's details (§4.6 `in-info`): the hero (avatar, name, members, the lock), quick actions, members,
 * what new members can read, the network and features, and leaving. [onCall] starts a call ("audio" or "video"),
 * null when calls can't be made here.
 */
@Composable
fun InfoScreen(chat: ChatHost, nav: Nav, conv: String, onCall: ((String) -> Unit)? = null) {
    val store = chat.store
    val version by store.version.collectAsState()
    val entry = remember(version) { store.entry(conv) }
    val cs = chat.session
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var renaming by remember { mutableStateOf(false) }
    var confirmLeave by remember { mutableStateOf(false) }
    var removing by remember { mutableStateOf<Member?>(null) }
    val host = chat.host ?: "the server"

    if (entry == null || cs == null) {
        // Left or removed: back to the list.
        LaunchedEffect(Unit) { nav.home() }
        return
    }
    val group = entry.isGroup
    val owner = store.amOwner(entry)
    val title = store.title(entry)
    // A bridge's portal: only its owner adds people (household members, when the bridge relays them, §10.6).
    val canAdd = group && (entry.info.bridges.isEmpty() || owner)

    fun act(block: suspend () -> Unit) {
        error = null
        scope.launch {
            try {
                block()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = e.userMessage(host)
            }
        }
    }

    var historySheet by remember { mutableStateOf(false) }
    val c = Nilaya.colors
    Column(modifier = Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
        Column(modifier = Modifier.widthIn(max = 720.dp).fillMaxSize()) {
            NAppBar("", onBack = { nav.pop() }) {
                if (group && owner) NIconButton(NIcons.Edit, "Rename the group", onClick = { renaming = true })
            }
            Column(
                modifier = Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(bottom = 16.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                // The hero.
                val other = store.avatarMember(entry)
                Column(modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                    PersonAvatar(title, other?.avatarUrl, other?.avatar, size = 88.dp, group = group, key = other?.addr ?: title, presence = store.presenceOf(entry))
                    NText(title, style = Nilaya.type.headline, modifier = Modifier.padding(top = 8.dp), maxLines = 2)
                    NText(
                        if (group) "${entry.info.members.size} members" else other?.addr?.let { shownAddr(it, store.discovery?.domain) } ?: "Direct chat",
                        style = Nilaya.type.body, color = c.muted,
                    )
                    ConvLockPill(chat, entry.info, onLevels = { nav.push(Route.LockLevels) }, modifier = Modifier.padding(top = 12.dp))
                }
                // Quick actions.
                val calls = entry.info.has(Feature.Calls)
                Row(
                    modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 0.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    QuickTile(NIcons.Phone, "Call", enabled = onCall != null && calls, modifier = Modifier.weight(1f)) { onCall?.invoke("audio") }
                    if (entry.info.bridges.isEmpty()) QuickTile(NIcons.Video, "Video", enabled = onCall != null && calls, modifier = Modifier.weight(1f)) { onCall?.invoke("video") }
                    QuickTile(NIcons.Search, "Search", modifier = Modifier.weight(1f)) { nav.push(Route.Search) }
                    if (canAdd) QuickTile(NIcons.PersonAdd, "Add", modifier = Modifier.weight(1f)) { nav.push(Route.AddMember(conv)) }
                }
                if (!calls) {
                    NText("Calls aren't available: ${entry.missingReason().replaceFirstChar { it.lowercase() }}", style = Nilaya.type.meta, color = c.muted, modifier = Modifier.padding(horizontal = 16.dp))
                }
                error?.let { NBanner(it, modifier = Modifier.padding(horizontal = 16.dp), tone = NTone.Danger) }

                if (group) {
                    SectionHeader("Members")
                    if (canAdd) NListRow(
                        title = "Add people", titleColor = c.accent,
                        leading = {
                            androidx.compose.foundation.layout.Box(
                                modifier = Modifier.size(40.dp).clip(CircleShape).background(c.accentSoft), contentAlignment = Alignment.Center,
                            ) { NIcon(NIcons.PersonAdd, tint = c.onAccentSoft, size = 22.dp) }
                        },
                        onClick = { nav.push(Route.AddMember(conv)) },
                    )
                    entry.info.members.sortedWith(compareBy({ !store.isMe(it.addr) }, { !it.owner }, { it.displayName.lowercase() })).forEach { m ->
                        val me = store.isMe(m.addr)
                        val name = if (me) "${m.displayName.ifBlank { "You" }} (you)" else store.memberName(m)
                        val network = if (entry.info.external) entry.info.memberNetwork(m) else null
                        val net = network?.let { Networks.label(it) }
                        NListRow(
                            title = name,
                            meta = listOfNotNull(if (m.owner) "Owner" else shownAddr(m.addr, store.discovery?.domain), net).joinToString(" · "),
                            leading = { PersonAvatar(if (me) m.displayName.ifBlank { "You" } else name, m.avatarUrl, m.avatar, size = 40.dp, key = m.addr, network = network, presence = store.presenceOf(m.addr, m.kind, m.network)) },
                            trailing = if (owner && !me) {
                                { NIconButton(NIcons.Close, "Remove $name", onClick = { removing = m }, tint = c.muted) }
                            } else null,
                        )
                    }
                }

                Column(modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) { ChatSection(entry, own = store.discovery?.features) }

                if (group && entry.info.has(Feature.SharedHistory)) {
                    SectionHeader("Messages")
                    NListRow(
                        title = "History for new members",
                        meta = if (entry.info.history == "shared") "Everything" else "From when they join",
                        icon = NIcons.History,
                        trailing = { NChevron() },
                        onClick = if (owner) { { historySheet = true } } else null,
                    )
                }
                if (group) {
                    NDivider(Modifier.padding(vertical = 8.dp))
                    NListRow(
                        title = "Leave group", titleColor = c.danger, strong = true,
                        leading = { NIcon(NIcons.Logout, tint = c.danger) },
                        onClick = { confirmLeave = true },
                    )
                }
            }
        }
    }

    if (historySheet) {
        SheetOverlay({ historySheet = false }) {
            Column(modifier = Modifier.padding(start = 8.dp, end = 8.dp, bottom = 16.dp)) {
                NText("What new members can read", style = Nilaya.type.title, modifier = Modifier.padding(start = 16.dp, end = 16.dp, bottom = 8.dp))
                listOf("joined" to "From when they join", "shared" to "Everything, including what was said before").forEach { (value, label) ->
                    val on = (entry.info.history == "shared") == (value == "shared")
                    NListRow(
                        title = label, leading = { NRadio(on) },
                        onClick = { historySheet = false; if (!on) act { cs.setHistory(conv, value) } },
                    )
                }
            }
        }
    }
    if (renaming) {
        var value by remember { mutableStateOf(entry.info.title.orEmpty()) }
        NDialog(onDismiss = { renaming = false }, title = "Rename the group") {
            NTextField(value, { value = it }, label = "Name")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { renaming = false }, style = NButtonStyle.Text)
                NButton("Save", enabled = value.isNotBlank(), onClick = {
                    renaming = false
                    act { cs.rename(conv, value) }
                })
            }
        }
    }
    removing?.let { m ->
        val name = store.memberName(m)
        NDialog(onDismiss = { removing = null }, title = "Remove $name?") {
            NMeta("$name stops getting this group's messages. You can add them back later.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { removing = null }, style = NButtonStyle.Text)
                NButton("Remove", style = NButtonStyle.Danger, onClick = {
                    removing = null
                    act { cs.removeMember(conv, m.addr) }
                })
            }
        }
    }
    if (confirmLeave) {
        NDialog(onDismiss = { confirmLeave = false }, title = "Leave $title?") {
            NMeta("You stop getting its messages, and it leaves your list. Someone in it can add you back.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Cancel", onClick = { confirmLeave = false }, style = NButtonStyle.Text)
                NButton("Leave", style = NButtonStyle.Danger, onClick = {
                    confirmLeave = false
                    val me = store.me?.addr ?: return@NButton
                    act {
                        cs.removeMember(conv, me)
                        nav.home()
                    }
                })
            }
        }
    }
}

/** A quick action tile (§4.6): 72 dp, radius 16, sf2, the icon in the accent over its label; 45% when unavailable. */
@Composable
private fun QuickTile(icon: NIcons, label: String, modifier: Modifier = Modifier, enabled: Boolean = true, onClick: () -> Unit) {
    val c = Nilaya.colors
    Column(
        modifier = modifier.height(72.dp).alpha(if (enabled) 1f else 0.45f).clip(RoundedCornerShape(16.dp)).background(c.surface2)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterVertically),
    ) {
        NIcon(icon, tint = c.accent, size = 22.dp)
        NText(label, style = Nilaya.type.label, color = c.fg, maxLines = 1)
    }
}
