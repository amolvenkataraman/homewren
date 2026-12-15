package com.amolven.hcp.session

import android.content.Context
import com.amolven.hcp.core.cache.Cache
import java.io.File

/**
 * The last sync on disk (core's [Cache]): `chat/head.json` plus `chat/c_….json` per conversation. Each file is
 * written to a temporary name and renamed, so a crash never leaves half a file. Conversation files first, the head
 * (with the event position) last. `chat/outbox.json` holds the text sends still on their way ([Cache.Outbox]),
 * written whenever they change.
 */
class CacheFiles(context: Context) {
    private val dir = File(context.noBackupFilesDir, "chat")

    /** The kept head and its conversations, if they are there and belong to [deviceId]. */
    fun load(deviceId: String): Pair<Cache.Head, List<Cache.Conv>>? {
        val head = read("head.json")?.let(Cache::decodeHead) ?: return null
        if (head.deviceId != deviceId) return null
        val convs = head.convs.mapNotNull { id -> read(fileFor(id))?.let(Cache::decodeConv) }
        return head to convs
    }

    fun writeConv(id: String, conv: Cache.Conv) = write(fileFor(id), Cache.encodeConv(conv))

    fun writeHead(head: Cache.Head) {
        write("head.json", Cache.encodeHead(head))
        // Conversations we no longer have (left, removed) go.
        val keep = head.convs.map(::fileFor).toSet() + "head.json" + OUTBOX
        dir.listFiles()?.filter { it.name !in keep && !it.name.endsWith(".tmp") }?.forEach { it.delete() }
    }

    /** The sends kept for [deviceId], or null. */
    fun loadOutbox(deviceId: String): Cache.Outbox? = read(OUTBOX)?.let(Cache::decodeOutbox)?.takeIf { it.deviceId == deviceId }

    fun writeOutbox(outbox: Cache.Outbox) {
        if (outbox.sends.isEmpty()) File(dir, OUTBOX).delete() else write(OUTBOX, Cache.encodeOutbox(outbox))
    }

    fun clear() {
        dir.deleteRecursively()
    }

    private companion object {
        const val OUTBOX = "outbox.json"
    }

    private fun fileFor(id: String) = id.filter { it.isLetterOrDigit() || it == '_' } + ".json"

    private fun read(name: String): String? = runCatching { File(dir, name).takeIf { it.exists() }?.readText() }.getOrNull()

    private fun write(name: String, text: String) {
        dir.mkdirs()
        val tmp = File(dir, "$name.tmp")
        tmp.writeText(text)
        tmp.renameTo(File(dir, name))
    }
}
