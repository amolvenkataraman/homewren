package com.amolven.homewren.ui

import androidx.compose.runtime.snapshots.SnapshotStateList

/** Where the app is: a stack of screens, the top one shown. Kept as strings so it survives rotation. */
sealed interface Route {
    data object Conversations : Route
    data class ChatRoute(val conv: String, val jumpTo: String? = null) : Route
    data class Info(val conv: String) : Route
    data class AddMember(val conv: String) : Route
    data object Search : Route
    data object NewChat : Route
    data object Account : Route
    data object LockLevels : Route
    /** Settings opened on its "Message requests" page (§6.10), from the chat list. */
    data object Requests : Route
    /** Settings opened on "Approvals": who waits for me about a child (§6.13), from the chat list. */
    data object Approvals : Route
    /** Settings opened on "Your rules", on a child's account. */
    data object MyRules : Route
    /** Settings › Bridges (§10.1). */
    data object Bridges : Route
    /** Call a number (§10.11). */
    data object DialPad : Route

    fun encode(): String = when (this) {
        Conversations -> "list"
        is ChatRoute -> "chat|$conv|${jumpTo.orEmpty()}"
        is Info -> "info|$conv"
        is AddMember -> "add|$conv"
        Search -> "search"
        NewChat -> "new"
        Account -> "account"
        LockLevels -> "levels"
        Requests -> "requests"
        Approvals -> "approvals"
        MyRules -> "rules"
        Bridges -> "bridges"
        DialPad -> "dial"
    }

    companion object {
        fun decode(s: String): Route {
            val p = s.split('|')
            return when (p[0]) {
                "chat" -> ChatRoute(p[1], p.getOrNull(2)?.ifEmpty { null })
                "info" -> Info(p[1])
                "add" -> AddMember(p[1])
                "search" -> Search
                "new" -> NewChat
                "account" -> Account
                "levels" -> LockLevels
                "requests" -> Requests
                "approvals" -> Approvals
                "rules" -> MyRules
                "bridges" -> Bridges
                "dial" -> DialPad
                else -> Conversations
            }
        }
    }
}

/** [push] is open: beside the chat list, a wide window shows what the list opens in place of what was there. */
open class Nav(val stack: SnapshotStateList<String>) {
    val top: Route get() = Route.decode(stack.last())
    open fun push(r: Route) { stack += r.encode() }
    fun pop() { if (stack.size > 1) stack.removeAt(stack.lastIndex) }
    /** Opens a chat on top of the list, whatever was open. */
    fun openChat(conv: String, jumpTo: String? = null) {
        stack.clear()
        stack += Route.Conversations.encode()
        stack += Route.ChatRoute(conv, jumpTo).encode()
    }
    fun home() {
        stack.clear()
        stack += Route.Conversations.encode()
    }
}
