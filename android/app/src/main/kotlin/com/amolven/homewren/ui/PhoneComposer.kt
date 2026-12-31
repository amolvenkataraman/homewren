package com.amolven.homewren.ui

import android.annotation.SuppressLint
import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import com.amolven.nilaya.ui.NActionRow
import com.amolven.nilaya.ui.NIcons
import kotlinx.io.RawSource
import kotlinx.io.asSource

/** A file the person picked (photo picker or document picker), read through Android's content resolver. */
@SuppressLint("Recycle") // the cursor is closed by use {}
class UriUpload(private val context: Context, val uri: Uri) : Attachment {
    override val name: String?
    override val size: Long
    override val mime: String = context.contentResolver.getType(uri) ?: "application/octet-stream"

    init {
        var n: String? = null
        var s = -1L
        runCatching {
            context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { c ->
                if (c.moveToFirst()) {
                    n = c.getString(0)
                    if (!c.isNull(1)) s = c.getLong(1)
                }
            }
        }
        name = n
        size = s
    }

    override val isImage: Boolean get() = mime.startsWith("image/")

    override val preview: String get() = uri.toString()

    override fun open(): RawSource = (context.contentResolver.openInputStream(uri) ?: error("Can't read the file")).asSource()
}

/** The shared [Composer] with the phone's pickers: its photo picker, or any document. */
@Composable
fun PhoneComposer(state: ComposerState) {
    val context = LocalContext.current
    val onAdd = state.onAddAttachments
    var attachMenu by remember { mutableStateOf(false) }
    val photo = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia(20)) { uris ->
        if (uris.isNotEmpty()) onAdd(uris.map { UriUpload(context, it) })
    }
    val document = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        if (uris.isNotEmpty()) onAdd(uris.map { UriUpload(context, it) })
    }
    Composer(state, onPick = { attachMenu = true })
    if (attachMenu) {
        SheetOverlay(onDismiss = { attachMenu = false }) {
            if (state.canFiles) NActionRow(NIcons.Photo, "Photos or videos", "Pick one or more from your gallery") {
                attachMenu = false
                photo.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
            }
            if (state.canFiles) NActionRow(NIcons.File, "Files", "Pick one or more documents on the phone") {
                attachMenu = false
                document.launch(arrayOf("*/*"))
            }
            state.adds.forEach { add ->
                NActionRow(add.icon, add.title, add.meta) {
                    attachMenu = false
                    add.onClick()
                }
            }
        }
    }
}
