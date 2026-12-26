package com.amolven.homewren.core.net

import com.amolven.homewren.core.api.ConvParty
import com.amolven.homewren.core.api.Conversation

/**
 * A conversation's lock: five levels, worst last. The server computes it (`security` on the conversation, spec §5.4);
 * the header shows the worst of it and the account's connection lock ([SecurityLock], green/amber/red).
 *
 * The owner's rule: amber is for a potential middleman; another platform is yellow; local-only chats get their own
 * dark green, fully secure. Each level has its own lock shape and label, so colour is never the only signal.
 */
enum class ConvLevel(val wire: String, val label: String, val line: String) {
    /** Dark green, lock with a house: everyone is on this server. */
    Local("local", "Local only", "Everyone here is on your server. Nothing leaves it."),

    /** Green, closed lock: only paired, verified servers. */
    Secure("secure", "Secure", "Only servers you've verified."),

    /** Yellow, lock with a link: XMPP, Matrix, a bridge, or an HFCP server that isn't paired ("Unverified server"). */
    Platform("platform", "Another network", "Messages here also go to another network, whose servers see them."),

    /** Amber, lock with a warning mark: a tunnel or cloud host that keeps TLS end to end (sees who and when). */
    Middleman("middleman", "Third party in the path", "Someone in the path can see metadata, but not messages: who talks, and when, but not what's said."),

    /** Red, open lock: no encryption, a refused host, or a provider that decrypts the traffic. */
    Compromised("compromised", "Not secure", "Messages here go through a server Chat can't trust, or a provider that can read them."),
    ;

    companion object {
        /** A level by its name on the wire; an unknown one (a newer server) reads as [Platform]: not green, not alarming. */
        fun of(wire: String?): ConvLevel? = wire?.let { w -> entries.firstOrNull { it.wire == w } ?: Platform }

        /** The account's connection lock as a conversation level: green imposes nothing, amber and red always show. */
        fun of(account: LockState): ConvLevel = when (account) {
            LockState.Secure -> Local
            LockState.ThirdParty -> Middleman
            LockState.NotSecure -> Compromised
        }

        /** The worse of two levels (red > amber > yellow > green > dark green). */
        fun worst(a: ConvLevel, b: ConvLevel): ConvLevel = if (b.ordinal > a.ordinal) b else a
    }
}

object ConvLock {
    /**
     * The conversation's own level. Without `security` (older servers): local when federation is off and nobody is
     * bridged, else secure.
     */
    fun level(c: Conversation): ConvLevel {
        ConvLevel.of(c.security?.level)?.let { return it }
        val bridged = c.members.any { it.kind == "bridged" } || c.bridges.isNotEmpty()
        return if (c.federation == "off" && !bridged) ConvLevel.Local else ConvLevel.Secure
    }

    /** What the conversation's header shows: the worst of the conversation and the account's connection. */
    fun effective(c: Conversation, account: LockState?): ConvLevel =
        if (account == null) level(c) else ConvLevel.worst(level(c), ConvLevel.of(account))

    /** Whether the account's connection is what sets [effective] (then its own words apply: "Through Tailscale"). */
    fun fromAccount(c: Conversation, account: LockState?): Boolean =
        account != null && account != LockState.Secure && ConvLevel.of(account).ordinal >= level(c).ordinal

    /** The label for [level]: unpaired HFCP servers say "Unverified server" rather than "Another network". */
    fun label(level: ConvLevel, parties: List<ConvParty>): String {
        if (level != ConvLevel.Platform) return level.label
        val p = parties.filter { it.level == ConvLevel.Platform.wire }
        val unverified = p.isNotEmpty() && p.all { it.kind.lowercase() in setOf("hfcp", "server", "unverified", "unverified_server") }
        return if (unverified) "Unverified server" else level.label
    }
}
