package com.amolven.homewren.core.state

import com.amolven.homewren.core.api.InteractionUpdate
import com.amolven.homewren.core.api.Interaction
import com.amolven.homewren.core.api.AccountLimits
import com.amolven.homewren.core.api.Approval
import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.Child
import com.amolven.homewren.core.api.Children
import com.amolven.homewren.core.api.Later
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Member
import com.amolven.homewren.core.api.MemberAdded
import com.amolven.homewren.core.api.MemberRemoved
import com.amolven.homewren.core.api.Line
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.MessageStatus
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.core.api.ReactionChange
import com.amolven.homewren.core.api.ReadUpdate
import com.amolven.homewren.core.api.RequestInfo
import com.amolven.homewren.core.api.RequestRemoved
import com.amolven.homewren.core.api.Revoked
import com.amolven.homewren.core.api.SyncSnapshot
import com.amolven.homewren.core.api.Typing
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.text.Texts
import com.amolven.homewren.core.text.Times
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.serialization.KSerializer

/** Things that happen in the store that the app reacts to, beyond redrawing. Called on the store's thread. */
interface ChatListener {
    /** A message arrived or changed through the live event stream ([kind] is the event type; ephemeral ones too). */
    fun onMessage(entry: Entry, message: Message, kind: String) {}

    /** Someone's read marker moved (ours too: a read on another device clears its notifications). */
    fun onRead(conv: String, addr: String, n: Long, mine: Boolean) {}

    /** A batch of events (or one ephemeral event) has been applied. */
    fun onBatch() {}

    /** This device's session was revoked (`session.revoked`): wipe local data. */
    fun onRevoked() {}

    /** We left, or were removed from, a conversation. */
    fun onDropped(conv: String, byMe: Boolean, title: String) {}

    /** `call.started`, `call.updated`, `call.ended` (§6.9), after the store's call list is updated. */
    fun onCallEvent(event: Event) {}

    /** Someone new waits for me, a child's guardian (`approval.new`, §6.13), after the store has the list; empty once nobody does. */
    fun onApprovals(list: List<Approval>) {}
}

/** Fetches the store asks for while applying events; the session runs them. */
interface StoreEffects {
    /** We don't know this conversation yet (we were just added to it, or it is new). */
    fun loadConversation(id: String) {}

    /** Our unread count can't be worked out locally: ask for a fresh list. */
    fun refreshList() {}

    /** A reply quotes a message that isn't loaded. */
    fun fetchQuote(id: String) {}

    /** Message requests changed (`request.*`, §6.10): fetch `GET /requests` and hand it to [ChatStore.setRequests]. */
    fun loadRequests() {}

    /** The lines I may call from changed (`lines.updated`, §10.11): fetch `GET /me/lines` for [ChatStore.setLines]. */
    fun loadLines() {}

    /** My messages to send later changed (`later.updated`, §7.1): fetch them for [ChatStore.setLater]. */
    fun loadLater() {}

    /** Children's accounts changed (§6.13), or someone [new] waits: fetch them for [ChatStore.setChildren]. */
    fun loadChildren(new: Boolean) {}
}

/**
 * The client's model (web: store.ts): conversations, loaded messages, pending sends, typing, read markers and
 * unread counts, the event position. Rebuilt from `GET /sync` or the on-disk cache, then kept current by applying
 * events (§8). Not thread-safe: every call happens on one thread (the app's main thread; the test's thread), and
 * network work happens elsewhere and comes back to it. [version] changes whenever anything does.
 */
class ChatStore(
    private val now: () -> Long = System::currentTimeMillis,
) {
    private var ahead = 0L

    /**
     * Now, by the server's clock, which `started_at` and the like are by. A server without internet and without a
     * battery clock can be years off, and a call must ring all the same.
     */
    fun serverNow(): Long = now() + ahead

    private fun readClock(at: String?) {
        ahead = com.amolven.homewren.core.text.Times.parse(at)?.let { it.toEpochMilliseconds() - now() } ?: 0
    }

    var me: User? = null
        private set
    var deviceId: String = ""
        private set
    var discovery: Discovery? = null
        private set
    var addresses = Addresses(null)
        private set
    var lastSeq: Long = 0
        private set
    var ready: Boolean = false
        private set

    var listener: ChatListener = object : ChatListener {}
    var effects: StoreEffects = object : StoreEffects {}

    private val entries = LinkedHashMap<String, Entry>()

    /** Canonical address → display name, remembered across membership changes. */
    private val people = HashMap<String, String>()

    private val quotes = HashMap<String, Quote>()

    /** Conversation id → the call in progress there (§6.9): from `/sync`, `call.*` events and `GET …/call`. */
    private val callsByConv = LinkedHashMap<String, Call>()

    /** Pending message requests (§6.10), newest first: from `GET /requests`, kept current by `request.*` events. */
    var requests: List<RequestInfo> = emptyList()
        private set

    /** Presence (§6.12): who is online, idle, in do not disturb; your own status. */
    val presence = PresenceBook()

    fun setRequests(list: List<RequestInfo>) {
        requests = list
        changed()
    }

    /** The lines I may call from through a bridge (§10.11), mine and ones shared with me. */
    var lines: List<Line> = emptyList()
        private set

    fun setLines(list: List<Line>) {
        lines = list
        changed()
    }

    /** What my server sends later for me (§7.1), soonest first. */
    var later: List<Later> = emptyList()
        private set

    fun setLater(list: List<Later>) {
        later = list
        changed()
    }

    /** The children I look after (§6.13; every child for an admin), what waits for me about them, and my own rules on a child's account. */
    var children: List<Child> = emptyList()
        private set
    var approvals: List<Approval> = emptyList()
        private set
    var myChild: Child? = null
        private set

    fun setChildren(children: List<Child>, approvals: List<Approval>, mine: Child?, new: Boolean = false) {
        val waited = this.approvals.isNotEmpty()
        this.children = children
        this.approvals = approvals
        myChild = mine
        changed()
        if (if (approvals.isEmpty()) waited else new) listener.onApprovals(approvals)
    }

    // What this account may do in a conversation (§6.13, §6.15). The server decides; the screens leave out what it would refuse.

    /** Quiet hours stop me from writing here now. */
    fun hushed(e: Entry): Boolean = Children.quietStops(myChild, others(e))

    fun mayCall(e: Entry): Boolean = others(e).let { !Children.quietStops(myChild, it) && !Children.stops(myChild, myChild?.rules?.calls, it) && !AccountLimits.stops(me?.limits?.calls, it) }

    fun mayAttach(e: Entry): Boolean = others(e).let { !Children.stops(myChild, myChild?.rules?.files, it) && !AccountLimits.stops(me?.limits?.files, it) }

    /** Commands and buttons of mine that a bot hasn't answered (§11.7). */
    var interactions: List<Interaction> = emptyList()
        private set

    // Answers can overtake the reply that tells an interaction's id: true, it was answered; false, the bot works on it.
    private val early = HashMap<String, Boolean>()

    fun interactionsIn(conv: String): List<Interaction> = interactions.filter { it.conv == conv }

    /** A new press on a message replaces the one before. */
    fun addInteraction(i: Interaction) {
        interactions = interactions.filter { i.message == null || it.message != i.message } + i
        changed()
    }

    /** The server's [id] for it; the answer may have been here already. */
    fun interactionStarted(key: String, id: String) {
        val answered = early[id]
        if (answered == true) return dropInteraction(key)
        interactions = interactions.map { if (it.key != key) it else it.copy(id = id, state = if (answered == false) Interaction.State.Working else it.state) }
        if (interactions.none { it.id == null }) early.clear()
        changed()
    }

    /** Nothing came back for a while. */
    fun interactionSilent(key: String) {
        interactions = interactions.map { if (it.key == key && it.state == Interaction.State.Waiting) it.copy(state = Interaction.State.Silent) else it }
        changed()
    }

    fun dropInteraction(key: String) {
        interactions = interactions.filter { it.key != key }
        if (interactions.none { it.id == null }) early.clear()
        changed()
    }

    private fun botAnswered(id: String? = null, edited: String? = null, working: Boolean = false) {
        val hit = interactions.firstOrNull { if (id != null) it.id == id else it.message == edited }
        if (hit != null) {
            interactions = if (working) interactions.map { if (it === hit) it.copy(state = Interaction.State.Working) else it } else interactions - hit
            changed()
        } else if (id != null && interactions.any { it.id == null }) early[id] = !working
    }

    /** Who can be mentioned in a conversation: the name shown there, and the address. */
    fun mentionable(conv: String): List<Pair<String, String>> = entries[conv]?.let { e -> e.info.members.filter { !isMe(it.addr) }.map { nameIn(e, it.addr) to it.addr } }.orEmpty()

    private val _version = MutableStateFlow(0L)
    val version: StateFlow<Long> = _version

    sealed interface Quote {
        data class Loaded(val message: Message) : Quote
        data object Loading : Quote
        data object Missing : Quote
    }

    fun changed() {
        _version.value = _version.value + 1
    }

    private fun touch(e: Entry) {
        e.rev++
        changed()
    }

    // ---------------------------------------------------------------- addresses and people (§3.2)

    fun canon(addr: String?): String = addresses.canon(addr)
    fun same(a: String?, b: String?): Boolean = addresses.same(a, b)
    fun isMe(addr: String?): Boolean = me?.let { same(addr, it.addr) } == true

    private fun remember(addr: String, name: String) {
        if (addr.isNotBlank() && name.isNotBlank()) people[canon(addr)] = name
    }

    /** Names from the server's directory, for people I may have no chat with. */
    fun learnNames(users: List<User>) = users.forEach { remember(it.addr, it.displayName) }

    fun knowsName(addr: String): Boolean = isMe(addr) || canon(addr) in people

    fun personName(addr: String): String {
        val self = me
        if (self != null && isMe(addr)) return self.displayName.ifBlank { Addresses.localpart(self.addr) }
        bridgeName(addr)?.let { return it }
        return people[canon(addr)] ?: Phone.numberOf(addr)?.let(Phone::pretty) ?: Addresses.localpart(addr)
    }

    /**
     * A bridge's own user (`*discord/alice`, §10.1) as people read it: "Your Discord bridge", or "Alice’s Discord
     * bridge" for someone else's. Null for anyone else.
     */
    fun bridgeName(addr: String): String? {
        val domain = discovery?.domain
        val (net, owner) = Bridges.bridgeUserOf(addr, domain) ?: return null
        return Bridges.bridgeUserName(addr, me?.addr, Networks.label(net), people[canon(owner)], domain)
    }

    /** A member's name: a bridge's own user by whose it is, anyone else by their display name. */
    fun memberName(m: Member): String = bridgeName(m.addr) ?: m.displayName.ifBlank { Addresses.localpart(m.addr) }

    fun memberOf(e: Entry, addr: String): Member? = e.info.members.firstOrNull { same(it.addr, addr) }

    /** A person's name as shown in a conversation; "You" for us. */
    fun nameIn(e: Entry, addr: String): String {
        if (isMe(addr)) return "You"
        bridgeName(addr)?.let { return it }
        return memberOf(e, addr)?.displayName?.takeIf { it.isNotBlank() } ?: personName(addr)
    }

    fun myMember(e: Entry): Member? = e.info.members.firstOrNull { isMe(it.addr) }
    fun myReadN(e: Entry): Long = myMember(e)?.readN ?: 0
    fun amOwner(e: Entry): Boolean = myMember(e)?.owner == true
    fun others(e: Entry): List<Member> = e.info.members.filter { !isMe(it.addr) }

    /** A group's title, else its members' names; a direct conversation's other person. */
    fun title(e: Entry): String {
        if (e.isGroup) {
            e.info.title?.takeIf { it.isNotBlank() }?.let { return it }
            val names = others(e).map(::memberName)
            return if (names.isEmpty()) "Group" else names.joinToString(", ")
        }
        val other = others(e).firstOrNull() ?: return "Just you"
        return memberName(other)
    }

    /** Who a conversation's avatar shows: the other person in a direct one, null for a group. */
    fun avatarMember(e: Entry): Member? = if (e.isGroup) null else others(e).firstOrNull()

    // ---------------------------------------------------------------- reading

    fun entry(id: String): Entry? = entries[id]

    /** Conversations, most recent activity first. */
    fun conversations(): List<Entry> = entries.values.sortedByDescending(::activity)

    fun lastMessage(e: Entry): Message? {
        val loaded = e.messages.lastOrNull()
        val known = e.lastMessage
        return if (known != null && (loaded == null || known.n > loaded.n)) known else loaded
    }

    fun activity(e: Entry): Long = Times.millis(lastMessage(e)?.ts?.recv ?: e.info.createdAt)

    /** Names of the people typing in [e] now. */
    fun typingNames(e: Entry): List<String> {
        val t = now()
        return e.typing.filterValues { it > t }.keys.map { addr -> e.info.members.firstOrNull { canon(it.addr) == addr }?.displayName?.ifBlank { null } ?: personName(addr) }
    }

    /** A preview line worded for us (call rows: "No answer" for the caller, "Missed call" for the others). */
    fun preview(m: Message?): String = Texts.preview(m, ::isMe, ::personName)

    /** The call in progress in [conv], if any. */
    fun call(conv: String): Call? = callsByConv[conv]

    /** Every call in progress in our conversations. */
    fun calls(): List<Call> = callsByConv.values.toList()

    /** Records what `GET /conversations/{id}/call` said (null: no call there). */
    fun setCall(conv: String, call: Call?) {
        val before = callsByConv[conv]
        if (call == null || call.ended || entries[conv] == null) callsByConv.remove(conv) else callsByConv[conv] = call
        if (before != callsByConv[conv]) changed()
    }

    fun totalUnread(): Int = entries.values.sumOf { it.unread }

    /** A reply's quoted message: loaded, being fetched (asked for here), or gone. */
    fun quote(e: Entry, id: String): Quote {
        e.message(id)?.let { return Quote.Loaded(it) }
        val q = quotes[id]
        if (q == null) {
            quotes[id] = Quote.Loading
            effects.fetchQuote(id)
            return Quote.Loading
        }
        return q
    }

    fun setQuote(id: String, message: Message?) {
        quotes[id] = if (message != null) Quote.Loaded(message) else Quote.Missing
        changed()
    }

    fun forgetQuote(id: String) {
        quotes.remove(id)
    }

    // ---------------------------------------------------------------- unread (§6.5)

    /** Do the loaded messages include everything above our read marker? Then the count is exact. */
    private fun covered(e: Entry): Boolean {
        if (!e.hasMore) return true
        val lo = e.lowestN() ?: return false
        return lo <= myReadN(e) + 1
    }

    private fun countsAsUnread(m: Message, readN: Long): Boolean = m.n > readN && !m.deleted && !isMe(m.from.addr)

    private fun recount(e: Entry) {
        if (!covered(e)) return
        val readN = myReadN(e)
        e.unread = e.msgs.values.count { countsAsUnread(it, readN) }
    }

    private fun bumpRead(e: Entry, addr: String, n: Long) {
        var hit = false
        e.info = e.info.copy(members = e.info.members.map { m ->
            if (!same(m.addr, addr)) m else {
                hit = true
                if (m.readN < n) m.copy(readN = n) else m
            }
        })
        if (!hit) return
        if (isMe(addr)) {
            when {
                covered(e) -> recount(e)
                n >= e.info.lastN -> e.unread = 0
                else -> effects.refreshList()
            }
        }
    }

    /** Moves our read marker locally (the caller posts it to the server). */
    fun markReadLocal(e: Entry, n: Long) {
        val self = me ?: return
        bumpRead(e, self.addr, n)
        touch(e)
        listener.onRead(e.id, self.addr, n, mine = true)
    }

    // ---------------------------------------------------------------- conversations

    /** Inserts or updates a conversation from any server answer or event. */
    fun mergeConv(data: Conversation): Entry? {
        if (data.id.isBlank()) return null
        var e = entries[data.id]
        if (e == null) {
            e = Entry(data)
            entries[data.id] = e
        } else {
            val old = e.info
            val members = data.members.map { m ->
                // read_n never decreases; keep the higher of what we know.
                val o = old.members.firstOrNull { same(it.addr, m.addr) }
                if (o != null && o.readN > m.readN) m.copy(readN = o.readN) else m
            }
            e.info = data.copy(lastMessage = null, unread = null, members = members, lastN = maxOf(old.lastN, data.lastN))
        }
        for (m in e.info.members) remember(m.addr, m.displayName)
        data.lastMessage?.let { e.lastMessage = it }
        val unread = data.unread
        if (unread != null && !covered(e)) e.unread = unread
        recount(e)
        touch(e)
        return e
    }

    /** Forgets a conversation we left or were removed from. */
    fun dropConv(id: String, byMe: Boolean = false) {
        val e = entries.remove(id) ?: return
        callsByConv.remove(id)
        val title = title(e)
        changed()
        listener.onDropped(id, byMe, title)
    }

    // ---------------------------------------------------------------- messages

    /**
     * Inserts or updates a message by id. Events may carry an already edited message or a tombstone (§8: message
     * events carry current state), so this is always an upsert. [live] marks messages from the event stream.
     */
    fun upsertMessage(message: Message, live: Boolean = false, kind: String = "msg.new") {
        if (message.id.isBlank() || message.conv.isBlank()) return
        if (!message.persist) {
            addEphemeral(message, live)
            return
        }
        val e = entries[message.conv]
        if (e == null) {
            effects.loadConversation(message.conv)
            return
        }
        val m = message
        val prev = e.msgs[m.id]
        if (m.id in e.info.pins) {
            // Deleting unpins, without another event (§6.14).
            if (m.deleted) e.info = e.info.copy(pins = e.info.pins - m.id)
            if (m.deleted) e.pinnedMsgs.remove(m.id) else if (m.id in e.pinnedMsgs) e.pinnedMsgs[m.id] = m
            touch(e)
        }
        if (quotes.containsKey(m.id)) quotes[m.id] = Quote.Loaded(m)
        // Our own message from this device: drop its pending copy. Matched exactly by (device, txn), which the
        // server echoes on our own messages (§6.5).
        val matched = m.txn != null && m.from.device != null && m.from.device == deviceId && matchPending(e, m.txn)
        // Don't create a hole: an unknown message older than what is loaded is fetched when the person scrolls up.
        val lo = e.lowestN()
        if (prev == null && lo != null && m.n < lo && e.hasMore) {
            if (matched) touch(e)
            return
        }
        val wasCovered = covered(e)
        val readN = myReadN(e)
        e.msgs[m.id] = m
        e.sorted = null
        if (m.n > e.info.lastN) e.info = e.info.copy(lastN = m.n)
        if (e.lastMessage?.id == m.id) e.lastMessage = m
        val mine = isMe(m.from.addr)
        // Sending a message advances the sender's own read marker (§6.5), unless the server sent it later (§7.1).
        if (mine && prev == null && !m.sentLater) me?.let { bumpRead(e, it.addr, m.n) }
        if (!wasCovered && !mine) {
            val was = prev != null && countsAsUnread(prev, readN)
            val now = countsAsUnread(m, readN)
            if (now && !was) e.unread++ else if (!now && was) e.unread = maxOf(0, e.unread - 1)
        }
        recount(e)
        touch(e)
        if (live) listener.onMessage(e, m, kind)
    }

    private fun addEphemeral(m: Message, live: Boolean) {
        val e = entries[m.conv] ?: return
        if (e.ephemeral.any { it.id == m.id }) return
        e.arrived[m.id] = now()
        e.ephemeral = (e.ephemeral + m).takeLast(200)
        touch(e)
        if (live) listener.onMessage(e, m, "msg.new")
    }

    /** When a disappearing message arrived here (ms), for ordering it among stored ones. */
    fun arrivedAt(e: Entry, m: Message): Long = e.arrived[m.id] ?: Times.millis(m.ts.recv)

    /** Older messages from `GET /conversations/{id}/messages` (paging back, or a conversation's first page). */
    fun addHistory(convId: String, messages: List<Message>, more: Boolean) {
        val e = entries[convId] ?: return
        for (m in messages) if (!e.msgs.containsKey(m.id)) e.msgs[m.id] = m.copy(conv = m.conv.ifBlank { convId })
        e.sorted = null
        e.hasMore = more && messages.isNotEmpty()
        e.loadingOlder = false
        recount(e)
        touch(e)
    }

    /** The answer of `GET /conversations/{id}/pins` (§6.14). */
    fun setPinned(convId: String, messages: List<Message>) {
        val e = entries[convId] ?: return
        e.pinnedMsgs.clear()
        for (m in messages) e.pinnedMsgs[m.id] = m.copy(conv = m.conv.ifBlank { convId })
        touch(e)
    }

    fun setLoadingOlder(e: Entry, loading: Boolean) {
        e.loadingOlder = loading
        changed()
    }

    fun applyReaction(convId: String, change: ReactionChange, added: Boolean) {
        val e = entries[convId] ?: return
        val m = e.msgs[change.message] ?: return
        if (m.deleted) return
        val reactions = m.reactions.toMutableMap()
        var list = reactions[change.key].orEmpty().filterNot { same(it, change.addr) }
        if (added) list = list + change.addr
        if (list.isEmpty()) reactions.remove(change.key) else reactions[change.key] = list
        e.msgs[m.id] = m.copy(reactions = reactions)
        e.sorted = null
        touch(e)
    }

    // ---------------------------------------------------------------- pending sends

    fun addPending(p: Pending) {
        val e = entries[p.conv] ?: return
        e.pending = e.pending + p
        touch(e)
    }

    fun pending(conv: String, txn: String): Pending? = entries[conv]?.pending?.firstOrNull { it.txn == txn }

    fun updatePending(conv: String, txn: String, change: (Pending) -> Pending) {
        val e = entries[conv] ?: return
        if (e.pending.none { it.txn == txn }) return
        e.pending = e.pending.map { if (it.txn == txn) change(it) else it }
        touch(e)
    }

    fun removePending(conv: String, txn: String) {
        val e = entries[conv] ?: return
        if (matchPending(e, txn)) touch(e)
    }

    private fun matchPending(e: Entry, txn: String): Boolean {
        if (e.pending.none { it.txn == txn }) return false
        e.pending = e.pending.filterNot { it.txn == txn }
        return true
    }

    // ---------------------------------------------------------------- events (§8)

    /** Applies a batch from `/events` or a WebSocket `events` frame; anything at or below [lastSeq] is skipped. */
    fun applyEvents(events: List<Event>, next: Long? = null, at: String? = null) {
        readClock(at)
        for (ev in events) {
            if (ev.seq in 1..lastSeq) continue
            try {
                applyEvent(ev)
            } catch (e: Exception) {
                // One bad event mustn't stop the stream; the next sync brings current state anyway.
            }
            if (ev.seq > lastSeq) lastSeq = ev.seq
        }
        if (next != null && next > lastSeq) lastSeq = next
        changed()
        listener.onBatch()
    }

    private fun <T> Event.payload(serializer: KSerializer<T>): T = Hfcp.json.decodeFromJsonElement(serializer, data)

    private fun applyEvent(ev: Event) {
        val conv = ev.conv
        when (ev.type) {
            "conv.created", "conv.updated" -> mergeConv(ev.payload(Conversation.serializer()))
            "member.added" -> {
                val d = ev.payload(MemberAdded.serializer())
                val e = conv?.let { entries[it] }
                if (e == null || isMe(d.addr)) {
                    // We were added (or don't know the conversation yet): fetch it.
                    if (conv != null) effects.loadConversation(conv)
                    return
                }
                remember(d.addr, d.displayName)
                if (memberOf(e, d.addr) == null) {
                    // A new member's read marker starts at the conversation's current last_n (§6.4).
                    val member = Member(d.addr, d.displayName.ifBlank { personName(d.addr) }, if (d.role == "owner") "owner" else "member", e.info.lastN)
                    e.info = e.info.copy(members = e.info.members + member)
                }
                touch(e)
            }
            "member.removed" -> {
                val d = ev.payload(MemberRemoved.serializer())
                if (conv == null) return
                if (isMe(d.addr)) {
                    dropConv(conv, isMe(d.by))
                    return
                }
                val e = entries[conv] ?: return
                e.info = e.info.copy(members = e.info.members.filterNot { same(it.addr, d.addr) })
                e.typing.remove(canon(d.addr))
                touch(e)
            }
            "msg.new", "msg.edited", "msg.deleted" -> {
                val m = ev.payload(Message.serializer())
                upsertMessage(m.copy(conv = m.conv.ifBlank { conv.orEmpty() }), live = true, kind = ev.type)
                if (ev.type != "msg.new") botAnswered(edited = m.id) else m.interaction?.let { botAnswered(it.id) }
            }
            // What was said in a voicemail is written down now (§6.9): nothing to notify about.
            "msg.transcript" -> {
                val m = ev.payload(Message.serializer())
                upsertMessage(m.copy(conv = m.conv.ifBlank { conv.orEmpty() }), kind = ev.type)
            }
            "msg.status" -> {
                // A bridge's delivery report (§10.4): only the sender is told.
                val d = ev.payload(MessageStatus.serializer())
                val m = conv?.let { entries[it] }?.message(d.message) ?: return
                if (isMe(m.from.addr)) upsertMessage(m.copy(undelivered = if (d.status == "failed") d.reason.orEmpty() else null), kind = ev.type)
            }
            "lines.updated" -> effects.loadLines()
            "later.updated" -> effects.loadLater()
            "approval.new", "child.updated" -> effects.loadChildren(new = ev.type == "approval.new")
            "reaction.added", "reaction.removed" -> if (conv != null) applyReaction(conv, ev.payload(ReactionChange.serializer()), ev.type == "reaction.added")
            "read.updated" -> {
                val d = ev.payload(ReadUpdate.serializer())
                val e = conv?.let { entries[it] } ?: return
                bumpRead(e, d.addr, d.n)
                touch(e)
                listener.onRead(e.id, d.addr, d.n, isMe(d.addr))
            }
            "request.new" -> effects.loadRequests()
            "request.removed" -> {
                // An accepted request is followed by conv.created (visible to us only), which adds the conversation.
                val gone = runCatching { ev.payload(RequestRemoved.serializer()).conv }.getOrNull() ?: conv
                if (gone != null) requests = requests.filterNot { it.conv.id == gone }
                effects.loadRequests()
            }
            "session.revoked" -> {
                // User-scoped: only this device (or unspecified) means us.
                val d = runCatching { ev.payload(Revoked.serializer()) }.getOrDefault(Revoked())
                if (d.device == null || d.device == deviceId) listener.onRevoked()
            }
            "call.started", "call.updated", "call.ended" -> {
                val c = ev.payload(Call.serializer())
                val id = c.conv.ifBlank { conv.orEmpty() }
                val current = callsByConv[id]
                when {
                    ev.type == "call.ended" || c.ended -> if (current == null || current.id == c.id) callsByConv.remove(id)
                    entries[id] != null -> callsByConv[id] = c.copy(conv = id)
                }
                listener.onCallEvent(ev)
            }
            else -> {} // Unknown event types are ignored (forward compatibility).
        }
    }

    /** Typing indicators and disappearing messages (WebSocket only, §8): `{type, conv, at, data}`. */
    fun applyEphemeral(ev: Event) {
        when (ev.type) {
            "presence.snapshot" -> {
                runCatching { ev.payload(PresenceSnapshot.serializer()) }.getOrNull()?.let(::applyPresenceSnapshot)
                return
            }
            "presence" -> {
                runCatching { ev.payload(PresenceInfo.serializer()) }.getOrNull()?.let(::applyPresence)
                return
            }
        }
        val conv = ev.conv ?: return
        when (ev.type) {
            "typing" -> {
                val e = entries[conv] ?: return
                val d = runCatching { ev.payload(Typing.serializer()) }.getOrNull() ?: return
                if (isMe(d.addr)) return
                if (d.on) e.typing[canon(d.addr)] = now() + TYPING_MS else e.typing.remove(canon(d.addr))
                changed()
            }
            "msg.new" -> {
                val m = ev.payload(Message.serializer())
                addEphemeral(m.copy(conv = m.conv.ifBlank { conv }, persist = false), live = true)
                m.interaction?.let { botAnswered(it.id) }
                listener.onBatch()
            }
            "interaction.updated" -> botAnswered(ev.payload(InteractionUpdate.serializer()).id, working = true)
        }
    }

    // ---------------------------------------------------------------- presence (§6.12)

    /** A `presence.snapshot` or `GET /presence`: replaces everything. */
    fun applyPresenceSnapshot(s: PresenceSnapshot) {
        presence.snapshot(s, ::canon)
        changed()
    }

    /** One `presence` event; yours carries your status. */
    fun applyPresence(p: PresenceInfo) {
        presence.apply(p, ::canon, mine = isMe(p.addr))
        changed()
    }

    /** `PUT /me/status`'s answer. */
    fun setMyPresence(p: PresenceInfo) {
        presence.setMe(p, ::canon)
        changed()
    }

    /**
     * What [addr]'s avatar shows; null (nothing) for those without presence, or before the server has said. A bridged
     * person shows only a state their bridge reported (§6.12), someone on another HFCP server only one their server did:
     * unknown is nothing, never offline.
     */
    fun presenceOf(addr: String?, kind: String? = "person", network: String? = null): PresenceState? {
        if (!presence.known) return null
        if (Presence.bridgedPerson(addr, kind, discovery?.domain) || Presence.remoteHfcp(addr, kind, network, discovery?.domain)) {
            return presence[canon(addr)]?.takeIf { it.state != "offline" }?.let { PresenceState.of(it) }
        }
        if (!Presence.has(addr, kind, network, me?.addr, discovery?.domain)) return null
        return PresenceState.of(presence[canon(addr)])
    }

    /** A direct chat's other person's presence; null for groups and those without presence. */
    fun presenceOf(e: Entry): PresenceState? {
        if (e.isGroup) return null
        val m = avatarMember(e) ?: return null
        return presenceOf(m.addr, m.kind, m.network)
    }

    /**
     * Settings › Bridges' "People on Discord": the bridged people (`kind: bridged`, on [net]) of your direct portal
     * chats, each with its conversation, by name.
     */
    fun bridgedPeople(net: String): List<Pair<Entry, Member>> =
        entries.values.filter { it.info.isDirect }.mapNotNull { e ->
            others(e).firstOrNull { it.kind == "bridged" && (it.bridged?.net ?: it.addr.substringBefore('/')).equals(net, ignoreCase = true) }?.let { e to it }
        }.sortedBy { (_, m) -> memberName(m).lowercase() }

    /** Do not disturb is on (your status, or your combined state): no sounds, no pop-ups, calls don't ring. */
    fun quiet(at: kotlinx.datetime.Instant = kotlinx.datetime.Instant.fromEpochMilliseconds(now())): Boolean = Presence.quiet(presence.me, at)

    /** Drops typing indicators whose sender went quiet; true if any did. */
    fun expireTyping(): Boolean {
        val t = now()
        var any = false
        for (e in entries.values) if (e.typing.values.removeAll { it < t }) any = true
        if (any) changed()
        return any
    }

    // ---------------------------------------------------------------- starting points

    /** Who we are, before anything is loaded (sign-in, or the cache). */
    fun setIdentity(me: User, deviceId: String, discovery: Discovery) {
        this.me = me
        this.deviceId = deviceId
        this.discovery = discovery
        this.addresses = Addresses(discovery.domain)
        remember(me.addr, me.displayName)
        changed()
    }

    fun updateMe(user: User) {
        me = user
        remember(user.addr, user.displayName)
        changed()
    }

    fun updateDiscovery(d: Discovery) {
        discovery = d
        addresses = Addresses(d.domain)
        changed()
    }

    /** Rebuilds everything from `GET /sync` (§8, "Starting point"): follow from its seq afterwards. */
    fun bootstrap(snapshot: SyncSnapshot) {
        readClock(snapshot.now)
        val pendings = entries.values.flatMap { it.pending }
        entries.clear()
        for (c in snapshot.conversations) mergeConv(c)
        for ((cid, list) in snapshot.messages) {
            val e = entries[cid] ?: continue
            for (m in list) e.msgs[m.id] = m.copy(conv = m.conv.ifBlank { cid })
            e.sorted = null
            val lo = e.lowestN()
            e.hasMore = if (lo == null) e.info.lastN > 0 else lo > 1
            recount(e)
        }
        // Sends still on their way survive a resync.
        for (p in pendings) entries[p.conv]?.let { it.pending = it.pending + p }
        callsByConv.clear()
        for (c in snapshot.calls) if (!c.ended && entries[c.conv] != null) callsByConv[c.conv] = c
        lastSeq = snapshot.seq
        ready = true
        changed()
    }

    /** Restores what the cache kept, so the app opens at once and offline; then follow from [lastSeq]. */
    fun restore(seq: Long, conversations: List<Restored>, calls: List<Call> = emptyList()) {
        entries.clear()
        callsByConv.clear()
        for (c in conversations) {
            val e = mergeConv(c.info) ?: continue
            for (m in c.messages) e.msgs[m.id] = m
            e.sorted = null
            e.lastMessage = c.lastMessage
            e.hasMore = c.hasMore
            e.unread = c.unread
            recount(e)
        }
        for (c in calls) if (!c.ended && entries[c.conv] != null) callsByConv[c.conv] = c
        lastSeq = seq
        ready = true
        changed()
    }

    /** One conversation as the cache keeps it. */
    data class Restored(val info: Conversation, val messages: List<Message>, val lastMessage: Message?, val hasMore: Boolean, val unread: Int)

    /** What the cache should keep of [e]: its newest [keep] messages (never disappearing ones, never pending). */
    fun forCache(e: Entry, keep: Int = 50): Restored {
        val all = e.messages
        val kept = all.takeLast(keep)
        return Restored(e.info, kept, e.lastMessage, e.hasMore || kept.size < all.size, e.unread)
    }

    /** Forgets everything (sign-out, revoked). */
    fun reset() {
        me = null
        deviceId = ""
        discovery = null
        addresses = Addresses(null)
        entries.clear()
        people.clear()
        quotes.clear()
        callsByConv.clear()
        requests = emptyList()
        lines = emptyList()
        later = emptyList()
        children = emptyList()
        approvals = emptyList()
        myChild = null
        presence.clear()
        lastSeq = 0
        ready = false
        changed()
    }

    companion object {
        /** How long a typing indicator lasts without a refresh. */
        const val TYPING_MS = 6_000L
    }
}
