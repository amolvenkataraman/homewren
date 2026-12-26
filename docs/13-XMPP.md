# XMPP: apps, other servers and gateways

Off by default. The protocol details are in spec §14.

## XMPP apps (Conversations, Monal, Gajim, Dino)
Homewren can also speak XMPP, so existing XMPP apps sign in as your server's users and chat with people on HFCP apps: same conversations, same history (spec §14). Turn it on with a domain and Homewren's own certificate (XMPP can't go through an HTTP-only proxy):
```
HOMEWREN_DOMAIN=home.example HOMEWREN_XMPP=on HOMEWREN_TLS_CERT=cert.pem HOMEWREN_TLS_KEY=key.pem go run ./cmd/homewren
# ports: 5222 (STARTTLS, required) and 5223 (direct TLS); change with HOMEWREN_XMPP_ADDR / HOMEWREN_XMPP_TLS_ADDR
```
The certificate must cover `home.example` (apps check the XMPP domain, not the host name they dial). Uploads go over the HTTPS API, so `HOMEWREN_PUBLIC_URL` must be reachable by the phones. DNS lets apps find the server on their own:
```
_xmpp-client._tcp.home.example.  SRV 0 5 5222 chat.home.example.
_xmpps-client._tcp.home.example. SRV 0 5 5223 chat.home.example.
```
- **Account:** your Homewren username and password, as `you@home.example`. Without DNS, set the host and port by hand: in Conversations, "Hostname" and "Port" under advanced account settings (enable "Show advanced settings"); in Gajim, Accounts → your account → Connection → custom host and port; Dino has no manual host setting, so add the SRV records. Each app shows up as a device (`XMPP: <resource>`) in your list of devices.
- **Contacts:** everyone on your server is in your roster. Groups appear as rooms (`<conversation id>@groups.home.example`), joined automatically from bookmarks.
- **Encryption:** turn OMEMO off for contacts on this server. The server keeps history readable to your household by design and refuses encrypted messages with an explanation. Without PEP, apps usually fall back to plain on their own.
- **Push:** use F-Droid Conversations, which keeps its own connection. The Play Store build's push server (`p2.siacs.eu`) relays through Google and is refused, and so is the hosted `up.conversations.im`. With server-to-server on (below), push to a self-hosted app server works (Prosody's `mod_unified_push`, or the "up" proxy you run), and notifications carry only a count.
- **Other XMPP servers:** with `HOMEWREN_FEDERATION=open` (or `both`), Homewren also talks to other XMPP servers, so you can chat with `friend@jabber.org` and join rooms elsewhere. Those chats show as "Another network" (yellow lock) in HFCP apps. It needs TLS everywhere, a certificate covering `home.example` and `groups.home.example`, port 5269 (and 5270 for direct TLS, `HOMEWREN_XMPP_S2S_ADDR` / `HOMEWREN_XMPP_S2S_TLS_ADDR`) reachable from the internet, and DNS:
  ```
  _xmpp-server._tcp.home.example.         SRV 0 5 5269 chat.home.example.
  _xmpps-server._tcp.home.example.        SRV 0 5 5270 chat.home.example.
  _xmpp-server._tcp.groups.home.example.  SRV 0 5 5269 chat.home.example.
  ```
  To add someone from another XMPP server to a group, open the group to federation with "any server" first. An HFCP app can start a chat with an XMPP contact once they're known here (they wrote first, or you wrote from an XMPP app). Block spammers from your XMPP app (XEP-0191): a person, or a whole server.
- **Not yet:** avatars, end-to-end encryption.

## XMPP gateways (Slidge: Telegram, Signal, Mattermost)
Homewren accepts XMPP gateways such as [Slidge](https://slidge.im)'s slidgram (Telegram), slidgnal (Signal) and matteridge (Mattermost) as XMPP components (XEP-0114). Each one is a **bridge** (spec §10, §14.13): its contacts become bridged users, every household member must allow it before it can reach them, and HFCP apps show its lock (Telegram red; Signal amber, "encrypted to the home server", never end to end). Slidcord (Discord) is refused: it is a self-bot against Discord's terms. This is tested against a fake gateway only so far, not a real Slidge.

1. Turn on the component port, on the loopback (`HOMEWREN_XMPP=on` is needed):
   ```
   HOMEWREN_XMPP_COMPONENT_LISTEN=127.0.0.1:5347
   ```
2. Register the gateway as a bridge, as an admin. The `domain` is its own subdomain of your XMPP domain; `reaches` is what it connects to:
   ```
   curl -H "Authorization: Bearer $ADMIN" -d '{"net":"telegram","prefix":"tg.","name":"Telegram","federated":false,
     "reaches":["telegram.org"],"transport":"xmpp-component","domain":"telegram.home.example"}' https://chat.home.example/v1/admin/bridges
   ```
   The answer's `secret` is shown once. `POST /v1/admin/bridges/{id}/token` makes a new one (and drops the gateway's connection).
3. Run the gateway on the same machine, for example slidgram's config:
   ```
   jid = telegram.home.example
   secret = hcp_component_…
   server = 127.0.0.1
   port = 5347
   user-jid-validator = .*@home\.example
   upload-service = upload.home.example
   ```
   Don't set `use-attachment-original-urls`: Homewren removes links to refused hosts such as Telegram's, so files should come through your server's upload. Slidge may ask for XEP-0356 privileges; Homewren grants only sending messages as people who allowed it.
4. Each person allows the gateway in the app (Networks), then registers with it from an XMPP app (Conversations, Gajim): find `telegram.home.example` in the server's services and run "Register", or send `register` to it in a chat. Homewren passes this through but stores none of it. Their Telegram chats then appear in the app; groups appear as ordinary groups (Homewren joins them for the person).

People who use only HFCP apps can't register with a gateway yet; they need an XMPP app once.

**Security notes.**
- **The secret** is the gateway's whole credential: it can send as any contact on its network, and as people who allowed it. Keep it in the gateway's config only (readable by its user). The database stores a hash and a nonce; the secret is derived from `component.key` in `HOMEWREN_DATA_DIR`, so back that file up with the database and keep both private.
- **Keep the port on the loopback.** Component streams are plaintext. Homewren refuses LAN addresses unless `HOMEWREN_XMPP_COMPONENT_LAN=on` (anyone on the LAN could read the traffic) and public ones unless `HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS=on`; put the gateway on the same machine.
- **What the gateway sees:** every message in its portals, both ways, in plaintext, and its owner's status (online, away, do not disturb) if its lock is yellow or better. It sees nothing from conversations it isn't in, and a household member's other chats never reach it. The network behind it (Telegram, Signal) sees what that network always sees; that is why HFCP apps show the lock.
- **Only the account's owner writes through it.** Someone else added to a portal can read it but their messages aren't sent: the remote account belongs to one person.
