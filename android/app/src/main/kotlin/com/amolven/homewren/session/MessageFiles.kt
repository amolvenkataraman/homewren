// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.session

import android.content.ActivityNotFoundException
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Environment
import android.provider.MediaStore
import androidx.core.content.FileProvider
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.text.FileNames
import com.amolven.nilaya.ui.NNotices
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.withContext
import okhttp3.Request
import java.io.File
import java.io.IOException

/**
 * Opening a message's file in another app. It is fetched over the app's own checked connection ([Reach]) into the
 * private cache and handed over from there: a browser given the server's address couldn't open it at home, where the
 * server has its own certificate, and would keep the signed link in its history.
 */
class MessageFiles(private val context: Context, private val get: okhttp3.Call.Factory = Reach.files) {
    private val dir get() = File(context.cacheDir, "files")

    /** The file on the phone; fetched once, then kept for a day. */
    suspend fun fetch(f: FileRef): File = withContext(Dispatchers.IO) {
        val url = f.url ?: throw IOException("the file has no address")
        dir.listFiles().orEmpty().filter { it.lastModified() < System.currentTimeMillis() - DAY_MS }.forEach { it.deleteRecursively() }
        val own = File(dir, f.id.filter { it.isLetterOrDigit() || it == '_' }).apply { mkdirs() }
        val out = File(own, FileNames.safe(f))
        if (out.isFile && (f.size == null || out.length() == f.size)) return@withContext out
        val part = File.createTempFile("part", null, own)
        try {
            get.newCall(Request.Builder().url(url).build()).execute().use { r ->
                if (!r.isSuccessful) throw IOException("the server said ${r.code}")
                part.outputStream().use { to -> r.body!!.byteStream().copyTo(to) }
            }
            if (!part.renameTo(out)) throw IOException("couldn't keep the file")
            out
        } finally {
            part.delete()
        }
    }

    /** The app for this kind of file, with a right to read just this one. */
    fun intent(f: FileRef, file: File): Intent {
        val uri = FileProvider.getUriForFile(context, context.packageName + ".files", file)
        return Intent(Intent.ACTION_VIEW).setDataAndType(uri, f.mime ?: "application/octet-stream")
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
    }

    suspend fun open(f: FileRef) = coroutineScope {
        val slow = launch {
            delay(1_000)
            NNotices.show("Getting ${f.name ?: "the file"}…")
        }
        val file = try {
            fetch(f)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            NNotices.show("Couldn't get the file. Check your connection and try again.")
            return@coroutineScope
        } finally {
            slow.cancel()
        }
        try {
            context.startActivity(intent(f, file))
        } catch (_: ActivityNotFoundException) {
            val saved = withContext(Dispatchers.IO) { runCatching { save(f, file) }.getOrNull() } != null
            NNotices.show(if (saved) "No app here opens this kind of file. It's in your Downloads now." else "No app on this phone can open that file.")
        }
    }

    /** Into the phone's Downloads, through MediaStore: no storage permission. */
    private fun save(f: FileRef, file: File): Uri {
        val r = context.contentResolver
        val item = r.insert(MediaStore.Downloads.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY), ContentValues().apply {
            put(MediaStore.MediaColumns.DISPLAY_NAME, file.name)
            put(MediaStore.MediaColumns.MIME_TYPE, f.mime ?: "application/octet-stream")
            put(MediaStore.MediaColumns.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS)
        }) ?: throw IOException("no place for it")
        try {
            r.openOutputStream(item)!!.use { to -> file.inputStream().use { it.copyTo(to) } }
        } catch (e: Exception) {
            r.delete(item, null, null)
            throw e
        }
        return item
    }

    /** Signing out: nothing of this account stays. */
    fun wipe() {
        dir.deleteRecursively()
    }

    private companion object { const val DAY_MS = 24 * 3_600_000L }
}
