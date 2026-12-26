package com.amolven.homewren.core

import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.EventPage
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.SyncSnapshot
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.state.ChatListener
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.Entry
import com.amolven.homewren.core.state.StoreEffects
import kotlinx.serialization.Serializable

/**
 * A session recorded from a real homewren (android/core/src/androidUnitTest/resources/recorded-session.json, made by driving the
 * dev server's API as three users): Asha's `/sync` snapshot after one message in a direct chat with Bob, then every
 * event Asha's stream got while: Asha sent "Bring bread" (txn t-second, from this device); Bob replied, replied to
 * it, reacted 👍, edited his reply and deleted the second; Asha made the group "Family" with Bob; Bob added Carol;
 * Carol wrote "Hi all"; Asha renamed the group and set its history to shared, then removed Carol; Asha read the
 * direct chat up to Bob's message; Bob made "Book club" with Asha and removed her.
 */
@Serializable
data class Recorded(
    val suffix: String,
    val me: User,
    val device: String,
    val snapshot: SyncSnapshot,
    val events: EventPage,
    val revokedDevice: String,
    val discovery: Discovery,
) {
    val asha get() = "asha$suffix"
    val bob get() = "bob$suffix"
    val carol get() = "carol$suffix"

    val direct: String get() = snapshot.conversations.single { it.type == "direct" }.id
    fun event(type: String, nth: Int = 0): Event = events.events.filter { it.type == type }[nth]
    fun eventsUntil(type: String, nth: Int = 0): List<Event> = events.events.takeWhile { it !== event(type, nth) }
    fun message(type: String, nth: Int = 0): Message = Hfcp.json.decodeFromJsonElement(Message.serializer(), event(type, nth).data)

    companion object {
        fun load(): Recorded {
            val text = readFixture("recorded-session.json")
            return Hfcp.json.decodeFromString(serializer(), text)
        }
    }
}

/** A test fixture's text: a classpath resource on Android; an iOS port reads it from the test bundle. */
expect fun readFixture(name: String): String

/** Everything the store told the app, in order. */
class Recording : ChatListener, StoreEffects {
    val log = mutableListOf<String>()
    override fun onMessage(entry: Entry, message: Message, kind: String) { log += "message $kind ${message.id}" }
    override fun onRead(conv: String, addr: String, n: Long, mine: Boolean) { log += "read $addr $n" }
    override fun onRevoked() { log += "revoked" }
    override fun onDropped(conv: String, byMe: Boolean, title: String) { log += "dropped $title byMe=$byMe" }
    override fun onCallEvent(event: Event) { log += "call ${event.type}" }
    override fun loadConversation(id: String) { log += "load $id" }
    override fun refreshList() { log += "refreshList" }
    override fun fetchQuote(id: String) { log += "quote $id" }
    override fun loadRequests() { log += "requests" }
    override fun loadLines() { log += "lines" }
    override fun loadLater() { log += "later" }
    override fun loadChildren(new: Boolean) { log += "children new=$new" }
    override fun onApprovals(list: List<com.amolven.homewren.core.api.Approval>) { log += "approvals ${list.size}" }
}

/** A store bootstrapped from the recording's snapshot, as Asha on her first device. */
fun recordedStore(r: Recorded, clock: () -> Long = { 1_800_000_000_000L }): Pair<ChatStore, Recording> {
    val store = ChatStore(clock)
    val rec = Recording()
    store.listener = rec
    store.effects = rec
    store.setIdentity(r.me, r.device, r.discovery)
    store.bootstrap(r.snapshot)
    return store to rec
}
