// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core.text

import com.amolven.homewren.core.api.FileRef

object FileNames {
    /** The sender chose the name: only its last part, without what a file system might trip over. */
    fun safe(f: FileRef): String {
        val n = f.name.orEmpty().substringAfterLast('/').substringAfterLast('\\').filter { it >= ' ' && it !in "<>:\"|?*" }.trim().trimStart('.')
        val ext = f.mime?.substringAfter('/')?.takeIf { m -> m.isNotEmpty() && m.all(Char::isLetterOrDigit) }?.let { ".$it" }.orEmpty()
        if (n.length <= MAX) return n.ifEmpty { f.id + ext }
        val end = n.substringAfterLast('.', "").let { if (it.isEmpty() || it.length > 10) "" else ".$it" }
        return n.take(MAX - end.length) + end
    }

    private const val MAX = 120
}
