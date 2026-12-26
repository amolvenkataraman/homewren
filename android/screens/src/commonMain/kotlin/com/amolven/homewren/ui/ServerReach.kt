package com.amolven.homewren.ui

import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.LookupOption
import com.amolven.homewren.core.api.LookupResult
import com.amolven.homewren.core.api.PickState
import com.amolven.homewren.core.api.Reaching
import com.amolven.homewren.core.net.ConvLevel

/*
 * The protocol picker's real data source (spec §6.10): your server's `GET /v1/lookup`, mapped onto the picker's
 * [Reach]. The picker shows what the server says and guesses nothing.
 */

/** [ReachLookup] backed by your server; [api] is the signed-in session's client (null when signed out). */
class ServerReach(private val api: () -> HfcpApi?) : ReachLookup {
    override suspend fun lookup(address: String): Reach {
        val client = api() ?: throw IllegalStateException("You're signed out.")
        return reachOf(client.lookup(address.trim()))
    }

    companion object {
        /** The address to start a chat with over [protocol] (§3.2): plain for HFCP, `xmpp:` for XMPP. */
        fun addressFor(address: String, protocol: ChatProtocol): String =
            Reaching.addrFor(address, protocol.name.lowercase())

        fun reachOf(r: LookupResult): Reach {
            val address = Reaching.displayAddr(r.addr)
            val domain = address.substringAfterLast('@')
            val state = Reaching.pickState(r, loading = false)
            val options = r.options.mapNotNull { optionOf(it, domain) }
            val hfcp = r.options.firstOrNull { it.network == "hfcp" }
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
                paired = if (state == PickState.Paired) "$domain is paired with your server, so chats with its people always use HFCP. Other protocols aren't offered for a paired server." else null,
                footnote = if (hfcp?.available == true && hfcp.trust == "open") "Pair with $domain to make HFCP chats Secure. Your server's admin can do this in Federation." else null,
            )
        }

        private fun optionOf(o: LookupOption, domain: String): ReachOption? {
            val protocol = when (o.network) {
                "hfcp" -> ChatProtocol.Hfcp
                "xmpp" -> ChatProtocol.Xmpp
                "matrix" -> ChatProtocol.Matrix
                else -> return null
            }
            val meaning = o.why.orEmpty()
            if (!o.available) return ReachOption(protocol, "", unavailable = unavailableText(o, domain))
            val level = ConvLevel.of(o.level) ?: ConvLevel.Platform
            val label = if (protocol == ChatProtocol.Hfcp && o.trust == "open" && level == ConvLevel.Platform) "Unverified server" else null
            return ReachOption(protocol, meaning, level, label)
        }

        private fun unavailableText(o: LookupOption, domain: String): String = when (o.code) {
            "reach.denied" -> "Your account can't talk to people there"
            "not_hfcp" -> "$domain doesn't run an HFCP server"
            "not_found" -> "No one by that name on $domain"
            "paired" -> "A paired server is reached over HFCP only"
            "xmpp.off" -> "Your server doesn't federate over XMPP"
            "not_xmpp" -> "No XMPP server answered for $domain"
            "federation.off" -> "Your server doesn't talk to other HFCP servers"
            "federation.unavailable" -> "$domain didn't answer. Try again later"
            else -> o.why?.trimEnd('.') ?: "Not available"
        }
    }
}
