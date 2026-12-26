package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.User
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NTextField
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay

/**
 * Account › Send crash log to…: pick a person on your server; the log goes to them as an ordinary message in your
 * direct chat. Nothing leaves for anyone else (no crash-reporting service).
 */
@Composable
fun CrashLogDialog(
    crashes: Int,
    me: String?,
    search: suspend (String) -> List<User>,
    onSend: (User) -> Unit,
    onDelete: () -> Unit,
    onDismiss: () -> Unit,
) {
    var query by remember { mutableStateOf("") }
    var people by remember { mutableStateOf<List<User>?>(null) }
    LaunchedEffect(query) {
        delay(250)
        people = try {
            search(query.trim()).filter { it.kind == "person" && it.addr != me }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            emptyList()
        }
    }
    NDialog(onDismiss = onDismiss, title = "Send crash log to…") {
        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            NMeta(
                "The app crashed ${if (crashes == 1) "once" else "$crashes times"} recently. The log holds where in the app it " +
                    "happened (stack traces) and the app and Android versions: no messages, names or passwords. It goes as " +
                    "a message to the person you pick, nowhere else.",
            )
            NTextField(query, { query = it }, label = "Person", placeholder = "Name or username", icon = NIcons.Search, modifier = Modifier.fillMaxWidth())
            Column(modifier = Modifier.heightIn(max = 260.dp).verticalScroll(rememberScrollState())) {
                val list = people
                when {
                    list == null -> NMeta("Looking…", modifier = Modifier.padding(8.dp))
                    list.isEmpty() -> NMeta("Nobody found.", modifier = Modifier.padding(8.dp))
                    else -> list.forEach { u ->
                        NListRow(
                            title = u.displayName.ifBlank { u.addr },
                            meta = u.addr,
                            leading = { PersonAvatar(u.displayName.ifBlank { u.addr }, u.avatarUrl, u.avatar, size = 36.dp, key = u.addr) },
                            onClick = { onSend(u) },
                        )
                    }
                }
            }
        }
        NButtonRow(modifier = Modifier.padding(top = 8.dp)) {
            NButton("Delete log", onClick = onDelete, style = NButtonStyle.Text)
            NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
        }
    }
}
