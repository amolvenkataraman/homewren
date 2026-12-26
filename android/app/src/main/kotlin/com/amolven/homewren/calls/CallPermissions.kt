package com.amolven.homewren.calls

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NMeta

/** What a call may use, once asked. */
data class CallGrants(val microphone: Boolean, val camera: Boolean)

private fun granted(context: Context, permission: String) =
    ContextCompat.checkSelfPermission(context, permission) == PackageManager.PERMISSION_GRANTED

/** The permissions a call asks for: the microphone, the camera for video, and Bluetooth headsets (Android 12+). */
private fun needed(video: Boolean): List<String> = buildList {
    add(Manifest.permission.RECORD_AUDIO)
    if (video) add(Manifest.permission.CAMERA)
    if (Build.VERSION.SDK_INT >= 31) add(Manifest.permission.BLUETOOTH_CONNECT)
}

/**
 * Asks for what a call needs, when it needs it, then runs the action. Without the microphone there is no call: a
 * dialog says so and how to allow it. Without the camera a video call goes on as voice only.
 *
 * Returns `ask(video) { grants -> … }`.
 */
@Composable
fun rememberCallPermissions(): (video: Boolean, then: (CallGrants) -> Unit) -> Unit {
    val context = LocalContext.current
    var pending by remember { mutableStateOf<Pair<Boolean, (CallGrants) -> Unit>?>(null) }
    var denied by remember { mutableStateOf(false) }
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { _ ->
        val (video, then) = pending ?: return@rememberLauncherForActivityResult
        pending = null
        if (!granted(context, Manifest.permission.RECORD_AUDIO)) {
            denied = true
            return@rememberLauncherForActivityResult
        }
        then(CallGrants(microphone = true, camera = video && granted(context, Manifest.permission.CAMERA)))
    }
    if (denied) {
        NDialog(onDismiss = { denied = false }, title = "The microphone is off for Chat") {
            NMeta("Calls need the microphone. Allow it in Settings › Apps › Chat › Permissions › Microphone, then try again.")
            NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
                NButton("Not now", onClick = { denied = false }, style = NButtonStyle.Secondary)
                NButton("Open settings", onClick = {
                    denied = false
                    runCatching {
                        context.startActivity(
                            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:${context.packageName}"))
                                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                        )
                    }
                })
            }
        }
    }
    return { video, then ->
        val ask = needed(video).filter { !granted(context, it) }
        if (ask.isEmpty()) {
            then(CallGrants(microphone = true, camera = video))
        } else {
            pending = video to then
            launcher.launch(ask.toTypedArray())
        }
    }
}
