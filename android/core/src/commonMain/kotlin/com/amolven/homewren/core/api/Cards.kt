// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core.api

import com.amolven.homewren.core.text.Texts
import kotlinx.serialization.Serializable

// Messages people change together (spec §6.5): polls and shared lists. Shapes and pure rules; the calls are in
// HfcpApi, the cards in the screens' Cards.kt. Web: lib/poll.ts and lib/list.ts.

@Serializable
data class PollOption(val text: String = "", val votes: List<String> = emptyList())

/** `poll` on a `msg.poll` message. */
@Serializable
data class Poll(val question: String = "", val options: List<PollOption> = emptyList(), val multiple: Boolean = false, val closed: Boolean = false)

@Serializable
data class ListItem(val id: String, val text: String = "", val done: Boolean = false)

/** `list` on a `msg.list` message. */
@Serializable
data class SharedList(val title: String = "", val items: List<ListItem> = emptyList())

/** What a poll's rows show, and what a tap on one sends. */
object Polls {
    const val MAX_QUESTION = 300
    const val MAX_OPTIONS = 12
    const val MAX_OPTION = 100

    data class Row(
        val text: String,
        val votes: List<String>,
        val mine: Boolean,
        /** The bar behind it: its share of the people who voted, 0 to 100. */
        val share: Int,
        /** Most votes, in a closed poll. */
        val won: Boolean,
    )

    /** The options as typed, ready to send; [error] says what is wrong. */
    data class Typed(val options: List<String>, val error: String?)

    /** How many people voted (one may choose several). */
    fun voters(p: Poll): Int = p.options.flatMap { it.votes }.distinct().size

    fun rows(p: Poll, isMe: (String) -> Boolean): List<Row> {
        val people = voters(p)
        val most = p.options.maxOfOrNull { it.votes.size } ?: 0
        return p.options.map { o ->
            Row(
                o.text, o.votes, mine = o.votes.any(isMe), share = if (people > 0) (100 * o.votes.size + people / 2) / people else 0,
                won = p.closed && most > 0 && o.votes.size == most,
            )
        }
    }

    /** My whole choice after a tap on option [i]. */
    fun choose(p: Poll, isMe: (String) -> Boolean, i: Int): List<Int> {
        val mine = rows(p, isMe).mapIndexedNotNull { at, r -> at.takeIf { r.mine } }
        if (i in mine) return mine - i
        return if (p.multiple) (mine + i).sorted() else listOf(i)
    }

    /** The poll as it will be once the server has my choice. */
    fun chosen(p: Poll, isMe: (String) -> Boolean, me: String, options: List<Int>): Poll =
        p.copy(options = p.options.mapIndexed { i, o -> o.copy(votes = o.votes.filterNot(isMe) + if (i in options) listOf(me) else emptyList()) })

    /** Blank options are left out. */
    fun read(typed: List<String>): Typed {
        val options = typed.map { it.trim() }.filter { it.isNotEmpty() }
        val same = options.groupBy { it.lowercase() }.values.firstOrNull { it.size > 1 }?.first()
        return Typed(options, if (options.size < 2) "Give at least two choices." else same?.let { "“$it” is there twice." })
    }

    /** "No votes yet", "1 person voted", "3 people voted". */
    fun turnout(p: Poll): String = when (val n = voters(p)) {
        0 -> "No votes yet"
        1 -> "1 person voted"
        else -> "$n people voted"
    }
}

/** A change to a list item on its way: a new item ([text] and no such id yet), other text, a tick, or its removal. */
data class ItemChange(val text: String? = null, val done: Boolean? = null, val gone: Boolean = false) {
    /** This one after an [earlier] one that is still on its way. */
    fun after(earlier: ItemChange?): ItemChange = ItemChange(text ?: earlier?.text, done ?: earlier?.done, gone || earlier?.gone == true)
}

object Lists {
    const val MAX_TITLE = 100
    const val MAX_ITEMS = 200
    const val MAX_ITEM = 200

    /** The items with my changes on top until the server has them, ticked ones last, otherwise in the order they were added. */
    fun shown(items: List<ListItem>, mine: Map<String, ItemChange>): List<ListItem> {
        val known = items.map { i -> mine[i.id]?.let { i.copy(text = it.text ?: i.text, done = it.done ?: i.done) } ?: i }
        val added = mine.filter { (id, c) -> c.text != null && items.none { it.id == id } }.map { (id, c) -> ListItem(id, c.text!!, c.done == true) }
        val here = (known + added).filter { mine[it.id]?.gone != true }
        return here.filter { !it.done } + here.filter { it.done }
    }

    private val bullet = Regex("""^\s*(?:[-*•☐☑]|\[[ xX]?])\s+""")

    /** Typed or pasted text as items: one per line, without bullets and empty lines. */
    fun toItems(text: String): List<String> = text.lines().map { it.replace(bullet, "").trim() }.filter { it.isNotEmpty() }
        .map { it.substring(0, Texts.offsetByCodePoints(it, MAX_ITEM)) }
}
