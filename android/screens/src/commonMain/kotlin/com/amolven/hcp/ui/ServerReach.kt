package com.amolven.hcp.ui

import com.amolven.hcp.core.api.HcpApi
import com.amolven.hcp.core.api.LookupOption
import com.amolven.hcp.core.api.LookupResult
import com.amolven.hcp.core.api.PickState
import com.amolven.hcp.core.api.Reaching
import com.amolven.hcp.core.net.ConvLevel

/*
 * The protocol picker's real data source (spec §6.10): your server's `GET /v1/lookup`, mapped onto the picker's
 * [Reach]. The picker shows what the server says and guesses nothing.
 */

/** [ReachLookup] backed by your server; [api] is the signed-in session's client (null when signed out). */
class ServerReach(private val api: () -> HcpApi?) : ReachLookup {
    override suspend fun lookup(address: String): Reach {
        val client = api() ?: throw IllegalStateException("You're signed out.")
        return reachOf(client.lookup(address.trim()))
    }

    companion object {
        /** The address to start a chat with over [protocol] (§3.2): plain for HCP, `xmpp:` for XMPP. */
        fun addressFor(address: String, protocol: ChatProtocol): String =
            Reaching.addrFor(address, protocol.name.lowercase())

        fun reachOf(r: LookupResult): Reach {
            val address = Reaching.displayAddr(r.addr)
            val domain = address.substringAfterLast('@')
            val state = Reaching.pickState(r, loading = false)
            val options = r.options.mapNotNull { optionOf(it, domain) }
            val hcp = r.options.firstOrNull { it.network == "hcp" }
            val who = r.options.firstNotNullOfOrNull { it.displayName?.takeIf(String::isNotBlank) }
            return Reach(
                address = address,
                who = who,
                summary = when (state) {
                    PickState.Choose -> "$domain runs more than one chat service"
                    PickState.None -> "There's no way to reach $address from here."
                    else -> "$domain offers one way to reach them"
                },
                options = options,
                approval = r.options.firstOrNull()?.takeIf { it.code == "approval.needed" }?.let { it.why ?: "Your guardians have to say yes first." },
                paired = if (state == PickState.Paired) "$domain is paired with your server, so chats with its people always use HCP. Other protocols aren't offered for a paired server." else null,
                footnote = if (hcp?.available == true && hcp.trust == "open") "Pair with $domain to make HCP chats Secure. Your server's admin can do this in Federation." else null,
            )
        }

        private fun optionOf(o: LookupOption, domain: String): ReachOption? {
            val protocol = when (o.network) {
                "hcp" -> ChatProtocol.Hcp
                "xmpp" -> ChatProtocol.Xmpp
                "matrix" -> ChatProtocol.Matrix
                else -> return null
            }
            val meaning = o.why.orEmpty()
            if (!o.available) return ReachOption(protocol, "", unavailable = unavailableText(o, domain))
            val level = ConvLevel.of(o.level) ?: ConvLevel.Platform
            val label = if (protocol == ChatProtocol.Hcp && o.trust == "open" && level == ConvLevel.Platform) "Unverified server" else null
            return ReachOption(protocol, meaning, level, label)
        }

        private fun unavailableText(o: LookupOption, domain: String): String = when (o.code) {
            "reach.denied" -> "Your account can't talk to people there"
            "not_hcp" -> "$domain doesn't run an HCP server"
            "not_found" -> "No one by that name on $domain"
            "paired" -> "A paired server is reached over HCP only"
            "xmpp.off" -> "Your server doesn't federate over XMPP"
            "not_xmpp" -> "No XMPP server answered for $domain"
            "federation.off" -> "Your server doesn't talk to other HCP servers"
            "federation.unavailable" -> "$domain didn't answer. Try again later"
            else -> o.why?.trimEnd('.') ?: "Not available"
        }
    }
}
