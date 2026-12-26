package com.amolven.homewren.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.text.Times
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NSearchField
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NChip
import androidx.compose.runtime.collectAsState
import androidx.compose.foundation.layout.defaultMinSize
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import com.amolven.homewren.core.text.now
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone

/** Searches every conversation's messages on the server (`GET /search`); a result opens the chat at that message. */
@Composable
fun SearchScreen(chat: ChatHost, nav: Nav) {
    var query by rememberSaveable { mutableStateOf("") }
    var results by remember { mutableStateOf<List<Message>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val focus = remember { FocusRequester() }
    val use24 = use24Hour()
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }

    LaunchedEffect(query) {
        val q = query.trim()
        if (q.length < 2) {
            results = null
            error = null
            return@LaunchedEffect
        }
        delay(350)
        val api = chat.session?.api ?: return@LaunchedEffect
        busy = true
        try {
            results = api.search(q, limit = 50).messages
            error = null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.userMessage(chat.host ?: "the server")
        } finally {
            busy = false
        }
    }

    var filter by rememberSaveable { mutableStateOf("All") }
    val c = Nilaya.colors
    val version by chat.store.version.collectAsState()
    val q = query.trim()
    // Chats whose names match, from what's on this phone.
    val chats = remember(version, q) {
        if (q.length < 2) emptyList() else chat.store.conversations().filter { chat.store.title(it).contains(q, ignoreCase = true) }.take(5)
    }

    Column(modifier = Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
        Column(modifier = Modifier.widthIn(max = 720.dp).fillMaxSize()) {
            // The search field in the app bar (§4.10 mo-search).
            Row(modifier = Modifier.fillMaxWidth().padding(start = 4.dp, end = 16.dp, top = 8.dp, bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                NIconButton(NIcons.Back, "Back", onClick = { nav.pop() })
                NSearchField(query, "Search chats and messages", Modifier.weight(1f), onValueChange = { query = it }, focusRequester = focus)
            }
            Row(modifier = Modifier.padding(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                listOf("All", "Chats", "Messages").forEach { f -> NChip(f, selected = filter == f, onClick = { filter = f }) }
            }
            val list = results
            LazyColumn(modifier = Modifier.weight(1f).padding(top = 8.dp)) {
                if (filter != "Messages" && chats.isNotEmpty()) {
                    item(key = "h-chats") { SectionHeader("Chats") }
                    items(chats, key = { "c-" + it.id }) { e ->
                        val other = chat.store.avatarMember(e)
                        NListRow(
                            title = chat.store.title(e),
                            leading = { PersonAvatar(chat.store.title(e), other?.avatarUrl, other?.avatar, size = 40.dp, group = e.isGroup, key = other?.addr ?: chat.store.title(e), presence = chat.store.presenceOf(e)) },
                            onClick = { nav.openChat(e.id) },
                        )
                    }
                }
                if (filter != "Chats") {
                    when {
                        error != null -> item(key = "err") { NMeta(error.orEmpty(), color = c.danger, modifier = Modifier.padding(16.dp)) }
                        q.length < 2 -> item(key = "hint") {
                            NMeta("Type at least two letters. Search covers saved messages in all your conversations, on your server.", modifier = Modifier.padding(16.dp))
                        }
                        list == null || busy && list.isEmpty() -> item(key = "busy") { NMeta("Searching…", modifier = Modifier.padding(16.dp)) }
                        list.isEmpty() -> item(key = "none") { NMeta("No messages found.", modifier = Modifier.padding(16.dp)) }
                        else -> {
                            item(key = "h-msgs") { SectionHeader("Messages · ${list.size}") }
                            items(list, key = { it.id }) { m ->
                                val e = chat.store.entry(m.conv)
                                val where = e?.let { chat.store.title(it) } ?: "A conversation"
                                val who = e?.let { chat.store.nameIn(it, m.from.addr) } ?: chat.store.personName(m.from.addr)
                                val at = Times.parse(m.ts.recv)
                                Row(
                                    modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 76.dp)
                                        .clickable(role = Role.Button) { nav.openChat(m.conv, jumpTo = m.id) }
                                        .padding(horizontal = 16.dp, vertical = 10.dp),
                                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                                ) {
                                    PersonAvatar(who, null, null, size = 40.dp, key = m.from.addr)
                                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                            NText(if (e?.isGroup == true) "$who · $where" else where, style = Nilaya.type.bodyLargeStrong, maxLines = 1, modifier = Modifier.weight(1f))
                                            NMeta(at?.let { Times.listTime(it, now(), TimeZone.currentSystemDefault(), use24 = use24) }.orEmpty(), maxLines = 1)
                                        }
                                        androidx.compose.foundation.text.BasicText(highlighted(chat.store.preview(m), q, c.accentSoft, c.onAccentSoft), style = Nilaya.type.body.copy(color = c.muted), maxLines = 2, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis)
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

/** [text] with each match of [q] marked in the accent container (§4.10). */
private fun highlighted(text: String, q: String, bg: androidx.compose.ui.graphics.Color, fg: androidx.compose.ui.graphics.Color): androidx.compose.ui.text.AnnotatedString =
    androidx.compose.ui.text.buildAnnotatedString {
        append(text)
        if (q.isEmpty()) return@buildAnnotatedString
        var at = text.indexOf(q, ignoreCase = true)
        while (at >= 0) {
            addStyle(androidx.compose.ui.text.SpanStyle(background = bg, color = fg), at, at + q.length)
            at = text.indexOf(q, at + q.length, ignoreCase = true)
        }
    }
