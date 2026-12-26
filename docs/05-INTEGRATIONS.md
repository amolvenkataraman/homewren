# Integration tier list (research from December 2026, updated 14 December 2026)

**Built in** means it ships with the server. **Bridge repo** means a separate AGPL repository, because those networks forbid or merely tolerate unofficial clients and can ban accounts. **Gateway** means a separate process in the bridges repo that is each opted-in member's own device or account on an open network, holding their keys; where that network is end-to-end encrypted, the encryption ends at the household server and apps must say "encrypted to the home server", never "end-to-end".

The full comparison of 30 networks (ranking, order of work, risks, sources) is at https://claude.ai/artifact/7b1DVJrCZurpgjhEhRUEQp, with MIMI and the EU DMA route at https://claude.ai/artifact/2cM7qotaAW6RpuVNmbiCrU (both private until shared).

## S: core, first to build
| Network | Route | Notes |
|---|---|---|
| XMPP | Native, built in. **Done** (Phase 3) | Clients (Conversations, Monal, Gajim, Dino) sign in as ordinary HFCP users, and server-to-server runs with open federation (spec §14). No OMEMO: the server advertises no PEP and refuses encrypted payloads with an explanation; an OMEMO device at the boundary may come later. Slidge gateways still need the XEP-0114 component port (Phase 5). |
| Matrix | Gateway through the owner's own Tuwunel, **Phase 7 (last)** | No Matrix apps, ever: people use HFCP apps. A separate `hcp-matrix` process in the AGPL bridges repo (mautrix-go appservice and crypto) sits between homewren and the owner's Tuwunel, acts as each member's Matrix device and ends Matrix encryption at the boundary; homewren stays plaintext and talks to it through the Bridges profile. matrix.org contacts are a labelled boundary whose lock names matrix.org; Tuwunel federates with it, homewren never contacts it. A full homeserver in Go (7a, 7b) stays optional. See `09-DECISIONS.md`. |
| WhatsApp | Bridge repo, Phase 4 | What families use. No personal-account API, so act as a linked device (whatsmeow via mautrix-whatsapp or slidge-whatsapp). WhatsApp's FAQ says unofficial linked clients violate its terms and accounts may be banned: an explicit breach, so opt-in behind a warning, with an older account on a real phone. Red lock. The EU DMA third-party route is closed to this family: Meta requires every partner user to be located in the EEA. |
| Telegram | Bridge repo (was "built in"), Phase 5 | telegram.org and t.me are refused hosts, so homewren itself must never contact them (spec §5.4); only a bridge may. The API terms allow third-party clients (own api_id, "Unofficial" in the name, honest read receipts and online status, self-destructing messages really deleted), but such accounts are "put under observation" and flooding is a permanent ban. Cheapest as slidgram on the component port; gotd/td (MIT) for a native Go bridge; a Bot API relay for groups is an add-on. Red lock. |
| Phone numbers | SMS/MMS in the app built in; relay phone and provider numbers as bridges, Phase 5 | See `06-PHONE.md`. The HFCP app as the default SMS app works on de-Googled phones (Android 15+ asks once to allow restricted settings for apps not installed from a store). Telnyx, Twilio, Plivo and the other SMS APIs are refused hosts, so provider numbers must be a bridge process. Carrier SMS is plaintext: red lock. |

## A: soon after
| Network | Route | Notes |
|---|---|---|
| Signal | Bridge repo, Phase 5 | Linked device via libsignal (mautrix-signal, signal-cli, slidgnal on the component port). No API. Signal's terms are silent on third-party clients and ban bulk messaging; ban reports unverified either way. Red lock (signal.org is a refused platform). |
| Delta Chat (chatmail) | Gateway, new Phase 5b | Wrap the official chatmail core (MPL-2.0, `deltachat-rpc-server`), one profile per opted-in member on the household's own mail domain; the gateway holds their OpenPGP keys. Edits, reactions, replies, read receipts and files all map. Encryption-only has been the default since June 2026; removing the opt-out was announced on 7 November 2026 but had not shipped by mid-December. Yellow lock when delivering straight to chatmail relays, amber through a smarthost, red to Gmail or Outlook mailboxes. |
| SimpleX | Gateway, new Phase 5b | One simplex-chat CLI per member on localhost (its WebSocket API has no authentication). Edits, reactions, replies, receipts and files map; no calls; files expire after about 48 hours, so copy them at once. The household can also run its own SMP and XFTP relays cheaply. Yellow lock. |
| Nostr | Gateway, new Phase 5b | NIP-17 gift-wrapped DMs; the gateway holds each member's key and runs a household inbox relay (khatru). No read receipts or calls; small groups only. Yellow lock. |
| Zulip, Mattermost (self-hosted) | Bridge repo | Official APIs and bot tokens; no federation HFCP can join. Mattermost comes nearly free as matteridge on the component port. Yellow when self-hosted, amber on their clouds. |
| IRC | Gateway | One connection per member (TLS and SASL), via soju as a sidecar; don't host Ergo (no server linking). Libera.Chat requires labelled bots and channel-op consent. Yellow with TLS. |
| Discord | Bot only, Phase 4 | A relay bot added by the server's admins; puppeting your own account is a forbidden "self-bot" (so Slidge's slidcord is refused). Privileged-intent review now starts at 10,000 users. Red lock. |

## B: worth it later
| Network | Route | Notes |
|---|---|---|
| ActivityPub DMs | Gateway | Host real actors on the household domain; DMs are plaintext direct posts on both servers. Block Meta's Threads. Mastodon E2EE (MLS over ActivityPub) is funded but 2027 at the earliest. |
| Google Messages (RCS) | Bridge repo, on request | QR pairing was removed in 2026: mautrix-gmessages now logs in with Google-account cookies plus an emoji confirmation, and needs a Google-equipped phone online. Encryption ends on that phone. Always red; no longer a cheap way to reach iPhones. |
| Bluesky DMs | Bridge repo, on request | DMs are not part of the AT Protocol: one central service run by Bluesky PBC (`api.bsky.chat`), app password with DM access. Not on the refuse list yet, so add it to show red. Encrypted DMs live in Germ (no public interop). |
| Rocket.Chat | Through the Matrix gateway, Phase 7 | Only if the other server bought Rocket.Chat's Federation add-on; Matrix v1.1, untested with Tuwunel. |
| Messenger | Bridge repo | mautrix-meta; medium ban risk. Red lock. |
| Slack | Document only | Non-Marketplace apps are limited to 1 request a minute and 15 objects (since May 2025); write no Slack code. Red lock. |

## C: on request or watch
MIMI (four working-group drafts, none in last call, nobody to federate with; keep HFCP's message model MIMI-compatible now), Session (wait for Protocol v2; moved to the Swiss foundation in 2024), Jami (active, with calls; 6 to 10 weeks), Threema (paid Gateway, bot identity only), iMessage (only via the household's own always-on Mac with BlueBubbles; red), Cwtch, Marmot / White Noise (MLS over Nostr; re-check at 1.0), Instagram (protocol change broke the bridge in July 2026), X DMs (official XChat API), LINE (one session at a time), Google Chat (Workspace only), Polyproto, Spacebar, Stoat (early or non-federated).

## D: skip for now
Microsoft Teams (personal accounts can't send via Graph; bots need Azure), the EU DMA route to WhatsApp and Messenger (EEA users only, NDA and audit rights, Meta stays the hub), WeChat, KakaoTalk, Viber (bots via partners at €115 a month), LinkedIn, Snapchat, Briar (maintenance mode since 9 July 2026), Tox (self-declared experimental crypto), Wire (any wire-server can federate, but only with other wire-servers and still work in progress), Germ (no open interop), BitlBee (dormant).

## Lock rules to fix before building bridges
- Single-operator chat services that aren't big tech are missing from `spec/third-party-hosts.json`, so a bridge to them would show yellow although one company sees everything. Proposed: a refuse category with `bsky.chat`, `threema.ch` and `wire.com` (Germ's hosts once known), and `threads.net` under `bigtech`; warn entries for vendor-hosted team chat (`zulipchat.com`; Mattermost and Rocket.Chat cloud hosts to confirm).
- The decision log calls matrix.org contacts amber, but spec §10.7 gives a federated bridge yellow unless a server is in `bigtech` (matrix.org is in `platforms`). Pick one.

## Bridge ecosystems to reuse
- **mautrix** (AGPL-3.0; mautrix-go library MPL-2.0): monthly releases, bridgev2 framework (WhatsApp, Signal, Telegram rewritten in Go in 2026, v26.11 on 16 November 2026). Read for reference; reuse code only in the AGPL bridge repo.
- **Slidge** (AGPL-3.0, Python, XMPP gateways: slidgram, slidgnal, slidge-whatsapp, matteridge): plugs in once the server speaks XEP-0114, but the component port must register each component as a bridge (`net`, `federated`, `reaches`, member consent, §10.7 lock). Otherwise its contacts arrive as XMPP addresses on the household's own subdomain and skip consent and the red lock.
- **matterbridge:** upstream dormant; the Codeberg fork is active and AGPLv3 for later commits; relay-style only.
