package com.amolven.homewren.ui

import java.text.BreakIterator

actual fun firstGrapheme(s: String): String? {
    val t = s.trim()
    if (t.isEmpty()) return null
    val it = BreakIterator.getCharacterInstance()
    it.setText(t)
    val end = it.next()
    return if (end == BreakIterator.DONE) t else t.substring(0, end)
}
