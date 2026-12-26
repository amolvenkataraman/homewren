# Decisions log

Changes to the original handoff, with the reason for each. Newest first. The feasibility review is at https://claude.ai/artifact/7igV76qfR4GV5e3FSG9vQC (private until shared). Entries from before 26 December 2026 were written with the old names and now show the new ones.

## 2026-12-26: new names: HFCP, Homewren and Chat (owner)
The protocol was called HCP and the server `hcpd`. Now the protocol is **HFCP** (Household Federated Communication Protocol) and this implementation, the server with its apps and bridges, is **Homewren**. People see neither: the browser tab, the installed web app and the phone just say **Chat**.
- **Why a new name:** `hcp:` is already a registered URI scheme, and HCP is HashiCorp's cloud.
- **Why two:** the protocol is for anyone to implement, so its name can't be that of one program. It gets a plain acronym and its own repository, `amolvenkataraman/hfcp`, which knows nothing of this server; the program gets a proper name. `spec/PROTOCOL-v0.1.md` stays here as this server's copy, because code comments and tests point at it, and changes go to the `hfcp` repository first. The claude.ai artifact of the spec isn't updated any more.
- **No compatibility on the wire.** Every name changed at once: `/.well-known/hfcp`, the `HFCP-` headers, the signed texts, `hfcp.call`. Accepting both would mean two spellings of every header and signed text for good. So a server on the new names can't federate with one on the old names, and can't serve its apps or bridges; everyone upgrades together (docs/03, "Upgrading from before the new names").
- **The database is converted once,** by migration 0140: the network and tier `hcp`, and the types of the messages the server writes. What people wrote isn't touched.
- **Old labels that stay,** because something already stored or set up depends on the exact text. Nobody sees them, and they aren't part of the protocol:
  - `hcp-bridge-secret-v1` (`internal/bridgehost/seal.go`): saved bridge logins are encrypted with it, and would become unreadable.
  - `hcp-component-v1` and the prefix `hcp_component_` (`internal/store/components.go`): an XMPP gateway's secret is derived with them, and stands in that gateway's own settings.
  - `hcp.` at the start of transaction ids sent to Matrix, and the column `from_hcp` (`internal/bridges/matrix`): a message sent again after a restart must carry the id the homeserver knows.
  - `hcp-matrix` and `HCPM_*`: the retired standalone gateway, whose data can still be imported (docs/11).
  - Migrations already applied: a changed file would no longer match its checksum.
  - `hcp.pushPrompt` and the browser database `hcp` in the web app: only to clean up after an old version.

## 2026-12-25: limits for any account, and attachments for children (owner's request)
The owner wants to give friends accounts without giving them unrestricted use of the server's address. Spec §6.15, §6.10, §6.13; migration 0130; `internal/store/limits.go`, `web/src/components/Limits.tsx`. Tests LI1 to LI7.
- **Reach has a new step, `servers`:** other servers and XMPP, but no bridges. A bridge is where a friend's messages leave through the household's own accounts.
- **Two numbers against spam** (proposed): new people outside a day, and messages outside an hour. The first is what spam needs; the second also stops a stolen account from flooding a group. Chats at home are never counted.
- **Limits are separate from children's rules.** No guardians, approvals or quiet hours: an adult's account isn't a child's. A child can have both, and both must say yes.
- **Attachments are stopped both ways.** One that may not be opened stays in the chat as "can't be opened", so nobody wonders what is missing. Families on the closest stage start with home and always reachable people only.
- **New accounts can start limited** (`new_accounts`), also for people who sign up themselves. Off at first. The web app fills in a proposal for a friend: paired servers, no bots or bridges, 5 new people a day, 60 messages an hour.
- **Restrictions, not logging.** The hourly count is in memory and forgets after an hour. For new people the server keeps whom a limited account wrote to first, to know who is new; no screen or API shows it.

## 2026-12-25: the Android app, run for real (owner's first priority; the choices below are proposed)
The app had never run outside unit tests. It now ran on an emulator (Android 11 without Google services) against this server; what was found and fixed is in `android/TESTING_ON_PHONE.md` and the commits.
- **The connection is kept while the phone sleeps** (proposed): the processor stays awake for up to a minute after the connection is lost, ten seconds per message, and a look every quarter of an hour. Without it a dead connection went unnoticed until the phone was picked up. It costs battery; how much, only a real phone can say.
- **A server with its own certificate is also tried on mobile data.** Its address may be the only one there is (a VPN, a forwarded port); its key is checked before anything is sent.
- **Files are fetched by the app and handed on,** never opened as a link: a browser doesn't accept the home's own certificate, and another app has no business with a signed link.
- **`GET /addresses` always says how file URLs begin** (`api`), also on a server without a public address: apps at home showed no pictures there. Spec §4.1.
- **Not shown yet: a whole call.** The emulator can't run one (its microphone stops Android's sound service), so calls are the first thing to try on a phone.

## 2026-12-25: pinned messages (proposed)
Spec §6.14; `internal/store/pins.go`, `web/src/components/Pins.tsx`.
- **Anyone in the chat pins and unpins, for everyone.** Proposed: in a household, asking an owner to pin the Wi-Fi password is silly. At most 20.
- **A pin is only the message's id.** The event says which, never what, so a deleted message leaves nothing in the event log, and deleting unpins.
- **One line under the header,** which opens to show them in full; a tap goes to the message. A pinned list or poll stays easy to find.
- **They work across paired servers,** kept by the chat's host. Not offered where someone is on another network.

## 2026-12-25: household tools, one way in (proposed)
- **Web: one "+" beside the attach button** holds everything else a message can be. The Android app has no screens for them yet: it shows a poll or a list as text.

## 2026-12-25: send later (proposed)
Spec §7.1; `internal/store/later.go`, `internal/api/later.go`, `web/src/components/Later.tsx`.
- **The server keeps and sends it,** so a phone that is off or lost doesn't matter. It waits in Postgres like everything else; the loop looks at what is due next and at least every 30 seconds.
- **Never twice:** it goes through the ordinary way in with a `txn` made of its id, here and at another server's. A crash at any moment leaves either no message or one (`TestLaterRestart`, `TestLaterAcrossServers`).
- **More than a day late, it isn't sent by itself.** Proposed: after a power cut, "dinner is ready" from Tuesday shouldn't arrive on Friday. The author sees it and chooses. Less than a day late, it goes as soon as the server is back.
- **It moves no read marker:** nobody should look as if they read the chat at 8:00 because a message went out then. For that, a person's own marker in a chat hosted elsewhere now moves when their server gets the host's answer (`ClaimFedSend`), not from the host's feed.
- **Works in every chat,** other networks included, as it asks nothing of anyone else. Not for disappearing messages, polls or lists.
- **Only its author knows.** Others can't tell afterwards that a message was written earlier. Proposed.

## 2026-12-25: household tools, cards (proposed)
Polls and shared lists needed the same thing: a message whose parts several people change. That is a **card** (spec §6.5; `internal/store/cards.go`, `internal/api/cards.go`, `web/src/components/Cards.tsx`).
- **One JSON value on the message, changed under its row lock**, rather than tables per kind. Changes made at the same time follow each other, deleting the message removes everything at once, and a new kind needs no migration.
- **`msg.edited` carries the changes,** so clients, other servers and the event log needed nothing new.

## 2026-12-25: shared lists (proposed)
Spec §6.5; `internal/store/lists.go`, `web/src/components/List.tsx`.
- **Every change names one item,** and the server makes them one after the other. Two people adding, ticking and clearing at once lose nothing (`TestListEditedAtOnce`). If two reword the same item, the later wording stays.
- **Anyone in the chat can change a list,** like a list on the fridge. Proposed. Nothing records who ticked what.
- **"Clear ticked" removes for good.** Removed items leave only their ids behind, without text, so a late retry can't bring one back.
- **They work across paired servers;** where someone is on another network the app doesn't offer them, as with polls.

## 2026-12-25: household tools, for apps that don't know them (proposed)
- **The server writes the fallback, again with every change.** An older server or app shows text that stays right. XMPP and Matrix get the text as it was sent and no corrections: one per vote or tick would be noise there.
- **The message schema takes any `msg.` type,** so a validator from before polls doesn't refuse them.

## 2026-12-25: polls (proposed)
Spec §6.5; `internal/store/polls.go`, `web/src/components/Poll.tsx`.
- **Votes are open**, like reactions: in a family, who can come on Saturday matters more than how many. Proposed; there are no secret polls.
- **One or several choices, changed or taken back until it is closed.** The question and options can't be changed afterwards: people voted on what they saw.
- **They work in groups across paired servers** when both run this version. Where someone is on XMPP, a bridge or an older server the app doesn't offer them, as with every feature not everyone has; a poll sent before they joined reads as text there.
- **Bots may ask but not vote.**

## 2026-12-25: search that finds what people mean, and voicemail as text
Spec §7 and §6.9; `internal/textfold`, `internal/store/search.go`, `internal/speech`; migrations 0073 and 0074. How it works: `03-ARCHITECTURE.md`, Search.
- **Fast for every word.** On 1.2 million messages (real public chats: NUS SMS, Topical-Chat, IRC logs; 60 chats, busy test machine), median, someone in 50 of the chats: "ok" 7.0 s before, 3 ms now; "the" 4.6 s, 3 ms; "外婆" 5.9 s, about 20 ms; a word used only years ago 1.4 s, 160 ms. Two searches stay above 300 ms: a word that is very common, but only in chats you aren't in (1.3 s before, about 450 ms now), and one for punctuation that hardly occurs, for someone in few chats (about 380 ms).
- **Other spellings without AI.** Sound keys and one-letter differences, in Go. Meaning isn't understood: "grandpa's house" doesn't find "dadaji ka ghar". An embedding model would need another engine and hours of indexing (tried earlier); left out.
- **Hashes, not words, in the index,** so it is no second copy of what people wrote. It costs about 0.5 KB a message.
- **Only when asked for** (`similar=true`), so apps written before keep getting what they expect. The web app asks for it.
- **Arabic and Hebrew** are found by typing Latin letters, by their consonants only, so results are rougher there.
- **A result from long ago opens that part of the chat** (`loadAround` in `web/src/lib/store.ts`). Before, it paged back at most 50 times and then said the message wasn't available.
- **Speech to text runs in plain Go.** Measured on this machine, one core: Go with 60 lines of assembly 47 GFLOP/s, WebAssembly (wazero) 10, plain Go 9. So Whisper is computed by our own code (about 1,300 lines), and no new library came in. On three clips its text matched the native library sherpa-onnx, with the same model, apart from commas. The demo's voicemail came out right but for the names ("Mira", "Patti") and one slip ("the first found" for "I found").
- **WebAssembly was not chosen**: five times slower, and the published builds need a browser around them.
- **In a process of its own,** because of its memory: if that runs out, Linux ends the worker, not Homewren.
- **Checked** on eight clips, most of them clean recordings, in English, German, Spanish and French. Not checked: Hindi or Tamil, noisy phones, ARM computers (it should work there, slowly).
- **Proposed, for the owner:** (1) whether to turn it on at home, and with which model: `base` is suggested, it was as good as `small` on the demo; (2) whether each person should be able to say no to it for the voicemails they leave; (3) call recordings the same way, for the people who were in the call only: an hour would take about 12 minutes of one core with `base`. Not built.
- **Not done:** the Android app shows neither the filters nor transcripts yet.

## 2026-12-25: bugs found in the security and backup checks
Each has a test that failed before.
- **After a restore from a backup, nobody silently misses messages** (spec §8, §12.5; migration 0044; `internal/store/history.go`). The event counter used to go back and give out the same numbers again. A paired server that was ahead got nothing more, for ever, and a phone that had been offline could skip messages.
  - **No history id in the protocol.** The counter jumps past everything it can have given out and the jump is remembered, so the position apps and servers already send says which history it is from. Apps and paired servers that aren't updated benefit too.
  - **A restored dump is noticed by itself:** the database notes which tables it lives in, and a dump put back lives in new ones. A disk snapshot looks unchanged from inside, so there an admin runs `homewren new-history`. Until then both servers show and log the error.
  - **Proposed: a paired server keeps the messages its partner lost.** They may be the only copy. The alternative is to delete them there too, so both sides look the same.
- **`docker compose up` builds the server again.** The Dockerfile didn't copy `third_party/` and `spec/`; a test now compares it with what the build needs. `/data` also belongs to Homewren's own user there.
- **Editing an old message no longer shows it to people who joined later** (spec §6.4, §12.5). The event carries the whole message, files included, and only the event's own age was checked. The same for bots and other servers.
- **A held or declined person's read marker isn't stored or shown to anyone** (spec §6.10).
- **Nothing is written in the name of someone after their removal.** A send, edit, reaction or deletion at the same moment could slip in behind it.
- **One person puts at most 20 different reactions on a message** (spec §7; proposed number). There was no limit, and one member could make a message grow for everyone.
- **A disappearing message can only reply to a message of its own chat**, as every other reply (spec §6.5).
- **Changing a password or disabling an account ends sign-ins that were under way too.** The password check takes a moment, and a login or an XMPP connection past it got a session that nothing closed. A session is now made only if the password that was checked is still the account's. XMPP connections also have 45 seconds to finish signing in.
- **The server's key survives its first caller hanging up.** Behind a proxy with federation off, one dropped request right after a start made the phones' check of the connection fail for everyone until the next restart.
- **Usernames made only of dots are refused** (spec §3.1). An admin couldn't disable or remove `..`, because it means something else in a URL. An account that already has such a name still signs in.
- **Refusing one person's upload no longer deletes the same file someone else is uploading at that moment.**
- **Searching for a rare word stays fast after broad searches.** Postgres kept one plan for every word; with 1.2 million messages a rare word then took about 870 ms, now about 80 (one test machine). The search is now planned for its own words each time.
- **Huge messages come in parts.** One member could fill a group with 200 KB messages, and every app opening it made the server build answers of hundreds of MB. A batch of events or a page of history now ends at about 4 MB, `GET /sync` at 8 MB (1 MB per conversation, one message at least). Apps already ask for the rest (spec §7, §8). What is kept in memory of disappearing messages is limited to 16 MB.

## 2026-12-25: children's accounts (proposed)
Built overnight from the roadmap's "Next", for the owner to look at. Spec §6.13; migrations 0050 to 0052; `internal/store/children.go` (the policy), `quiet.go`, `guardians.go`; `web/src/components/Children.tsx`. Tests KD1 to KD11.
- **One place decides.** The policy sits where reach already was (`partyOf.judge` in the store), so every network goes through it. Someone new waits as a held membership, like a request, but only the guardians see it.
- **Only one address leaves the house after a yes.** The child's server asks no other server about someone until a guardian approved them.
- **A group on another server can add someone we can't stop.** It is hidden from the child until the guardians answer, instead of left for good.
- **Approvals never show what was written.** Who and what are separate things, and a stranger's name is the most a child or guardian needs.
- **Restrictions, never logging or monitoring** (the rule of 2026-12-15). Checked against it: guardians see no message, no time and no count. Approvals used to say "sent 2 messages" and when someone wrote; both are gone from the API too. Nothing about the child's activity is recorded: the log holds changes to the settings, and the child reads the same one.
- **"Emergencies" are people, not numbers.** The server can't call emergency numbers (spec §10.11), so quiet hours never stop guardians, the trusted adult and people marked "always", and a guardian can lift them for the night.
- **Quiet hours use the household's time zone,** a new server setting taken from the first guardian's browser.

Choices for the owner (**proposed**, each easy to change):
  - K1. Only an admin marks an account as a child's; the guardians then run it. Otherwise anyone could take charge of anyone.
  - K2. Everyone on this server is household to a child. So sign-up is closed while a child's account exists: a child could otherwise make a second account, and a stranger would count as family.
  - K3. A guardian or admin can remove the trusted adult at once, because the wrong person may be named or turn out to be harmful. It is a separate, confirmed act: quiet hours, stages and blocks don't touch them. The child is always told who did it and when, in plain sight and not only in the log, and can ask for someone else. (First built so that only the child could remove them; changed the same night as a safety risk.) Someone from outside is blocked by it; someone at home stays household. Migration 0051.
  - K4. The trusted adult is not secret from the admin, and the app says so. Real secrecy needs end-to-end encryption.
  - K5. "Not now" lets the child ask again after a day.
  - K6. The stages' hours (20:00, 21:00, 22:00, none) are guesses.
  - K7. Marking an account hides its chats with people from outside until they are approved. Nothing is deleted.
  - K8. A grown-up's bot that reaches no other host is allowed; others need approval.
  - K9. Calls have a setting of their own: everyone the child may write to, home and always reachable people, or off. Guardians and the trusted adult always get through. It starts at "home and always reachable" for family only, and at "everyone" for the other stages. A group call is judged by everyone in the group, as anyone in it may join, unless a guardian or the trusted adult started it.
- **Not covered:** what a child writes in another network's own app (a bridge relays it after it was sent); a second account on someone else's server; the Android app, which shows the refusals as text but has no screens for this. The spec artifact wasn't republished.

## 2026-12-25: more fixes from the security check
- **Nobody's wrong guesses keep you out** (spec §5.3; migration 0089; `internal/limit`). Wrong passwords used to make everyone wait who tried that account, the owner included. Now each address waits for its own mistakes. Only when several unknown addresses guess at one account do all unknown addresses wait, and never one where you were signed in during the last 60 days (kept as salted hashes), over HTTP or XMPP.
  - **Proposed: `known_device` at sign-in.** Behind a tunnel or NAT that hides addresses, everyone has the same one. The web app keeps a hash of its last session's token and sends it, so your browser is told apart from a stranger. The Android app doesn't send it yet.
  - **What remains:** a new device at a new address waits (10 minutes at most) while many addresses are guessing at that account. So does a new device, or an XMPP app, behind a proxy that hides addresses. Set `HOMEWREN_TRUSTED_PROXIES` so Homewren sees the real ones.
- **Passwords sent at the same moment count together.** Dozens could pass before the first one had failed.
- **A wrong current password when changing it** counts and is logged like a wrong sign-in, for that session only.
- **Looking someone up says nothing about whom others talk to** (spec §6.10). A contact another member has on Discord or by phone number, a private bot, or somebody's bridge now gets the same answer as an address nobody has: in lookup, when adding or removing people, and over XMPP.
- **One member's bridge can't take over another's contact** (spec §10.3; migration 0090). Two bridges in one house still share a person, `matrix/bob:matrix.org`, with one name and picture. Which ID on the network means whom is now each bridge's own, and a bridge finds only the people it wrote down itself (or its owner's earlier bridge did). Existing bridges keep everyone they knew.
  - **Still shared, for the owner to decide:** the name, picture and handle. The last bridge to set them wins, so one member's bridge can rename a contact both have. The alternative is a profile per owner, with more to store and two names for one person in the house.
- **The pairing code protects both servers** (spec §12.2). Both servers now add a random number to it, and the inviting one promises its number before it sees the other's, so matching codes mean both admins paired with each other and nobody in between.
  - **Proposed: how older servers pair.** `POST /fed/pair` now takes two requests. A server that knows only the old form can still pair, if its domain publishes its key. One without a public address (LAN or VPN only) has to be updated first. Servers paired already notice nothing.
- **Your words stay yours in a chat hosted elsewhere** (spec §12.5). Your server keeps what you wrote as you sent or edited it there, whatever the other server's copy says. That server can still delete a message.
  - **As before, for the owner to know:** the hosting server also says who reacted, who has read what and who added whom, also for people here.
- **A stranger's files stay out until you accept them, and no server can fill your disk** (spec §12.7; migration 0091). The files in a request from another server are fetched when someone accepts it. After that, everything one server sends has a limit; past it, messages still arrive, without their files, and the log says so once a day.
  - **Proposed: the limits.** `HOMEWREN_UPLOAD_QUOTA` (2 GiB) for a server nobody paired, ten times that for a paired one. A family that shares many videos between two homes may need more: raise the setting.
  - A file is asked for once from every server that sends it, even when it is here already, so nobody can test which files a server holds.
  - **What remains:** if the other server is away for more than about an hour after you accept, or this one restarts meanwhile, that request's earlier files don't come. Later ones do.
- **Answers from other servers have a size limit** (spec §12.3, §12.5): 4 MiB, 32 MiB for a batch of events and 500 events in it. A server that answers "nothing new" at once is asked again after a second, not without a pause.
- **A server says nothing, and stores nothing, before it knows who asks** (spec §12.3). A request from another server now names its body's hash (`HFCP-Fed-Hash`, proposed; older servers ignore it), so the signature is checked first. Everyone who can't prove who they are gets the same refusal.
  - **What remains, until every paired server is updated:** requests without the new header are still taken, and checked after the body is read (two files at a time from one address). By waiting to see whether the body is read, someone could still tell that a domain is known here.
- **`HOMEWREN_FEDERATION=closed` means closed at once** (spec §12.1). Servers nobody paired are no longer pulled from after the change, and their keys are looked up again every hour while they are. A paired server may be at a private address only at the port you paired with, and only until you remove it.
- **Servers nobody paired come and go** (spec §12.5). Your server keeps pulling from one only while someone here has a chat or an open request with someone there, and otherwise for 10 minutes after it was last in touch, from at most 100 at once. It remembers at most 1,000 of them. A new invitation still arrives, because inviting gets in touch again. Paired servers are always pulled from.
- **Another server's errors can't sign you out** (spec §12.6). Only errors about what you asked for are passed on. The rest says that the other server can't be used right now. Its texts are cut short before they reach a log, the database or a screen.
- **A message from another server is checked like one sent here** (spec §12.5): its type, texts and files. It can't claim to come from a bridge, and a person's name in a chat comes from their own server only, also in the event that adds them.

## 2026-12-25: calls on bad connections (proposed)
The owner asked for improvements overnight, to choose from. Everything stays in the one binary, between a device and its own server. Spec §6.9 (Weak connections) and §12.11; `internal/sfu/{downlink,estimate,share,red,repair,quality}.go`; the lab is `tools/calllab`.
- **Padding packets were forwarded as a hole.** Browsers probe their link with empty packets. The server dropped them but left a gap in the numbers, so every listener asked again and again for packets that never were. Their bare headers now go on.
- **A listener could be left with an old list of whose track is whose,** when two people's tracks changed at the same moment: a silent or blank tile. Lists now leave in the order they were made. This happened in about 1 of 16 runs of `TestLeaveAndSlotReuse` on a busy machine.
- **The server measures each link itself** from the browser's reports of what arrived when, instead of only counting losses. A queue building up means the link is full, and it sends less. Loss that sending less doesn't cure is a bad radio, and it sends repeats.
- **Sound is repeated only while packets get lost** (RED, one or two earlier packets in each). Browsers understand it already, in both directions, so the web app needed nothing for it. It costs 32 to 64 kbit/s and is never used on a link that is full.
- **A weak listener no longer sets the publisher's quality.** Before, one bad link lowered the picture for everyone. Now only those with room for 500 kbit/s or more count. The weak listener gets a small second copy of the camera instead, or no picture for now, with a note that says so.
- **A second copy, not simulcast.** Pion can't ask for simulcast in an offer, and here the server always offers. An extra video line the app fills on request does the same, and costs the sender's uplink nothing while nobody needs it (at most 150 kbit/s while somebody does).
- **Repeats of sound are the same packet to the bit.** A changed packet under a used number would break the encryption (SRTP).
- **What a browser sends to test its link is not passed on.** It repeats pictures that arrived already. Listeners' browsers threw those away and reported them lost, so the server took good links for bad ones, and a picture needed up to a minute to become sharp.
- **Two people who start at the same moment never share a slot.** An older race: one of them stayed unseen or unheard (`TestSlotsAtOnce`).
- **Measured** (`tools/calllab`, Chrome, two people, medians of 3 runs, the machine busier for the runs before than for those after; one of the two has the bad link). Speech the listener's app had to make up, listening on the bad link: 9.5% before and 0.1% after at 10% loss, 29% and 2.5% at 30%, 45% and 0% at 300 kbit/s, 70% and 0.5% at 150. A good link has the same picture as before (960 wide). In a call of three where one has 400 kbit/s, the others see each other at 1054 kbit/s instead of 196. The price is a smaller picture on the bad link from 10% loss on (typically 480 wide instead of 960). Still poor: at 150 kbit/s the picture is paused most of the time and only the sound is good, and the camera of someone who loses 30% gives about 12 frames a second at 34 kbit/s, because the browser itself sends so little.
- **Proposed, the owner's to change:** the picture is given up below 50 kbit/s; from 8 in 100 packets lost, pictures go twice when both fit, which uses more of a mobile plan; everyone in a call sees who has a weak connection.
- **Not done:** a call over the HTTPS port when the media ports can't be reached; the note in the Android app (its picture stands still, the sound goes on); telling people on another server that a picture is paused (there the camera shows as off after 3 seconds).

## 2026-12-24: full review of the web app and the server (owner)
The owner asked for a check of the whole web app and server for odd behaviour, elegance and security, and for docs that explain how it works. Tests: `internal/api/audit_test.go`, `audit_fed_test.go`.
- **A write outlives its client.** A dropped connection could cancel a request between its commit and the moment others are told, so a message was stored but nobody was nudged. Writes now run to the end.
- **The first sign-up is admin only when nobody else can reach the server:** both the public URL and the listen address must be this machine's own. Before, the URL alone decided, and a test server on the LAN with the default URL gave admin to whoever came first.
- **Disabling a person stops their bots.** Their tokens went on working.
- **Pairing never replaces a paired server's key.** Someone with a fresh invite could name a known domain and take its place.
- **One bad event no longer stops a server's feed.** Malformed events and missing files from another server were retried forever, holding up everything behind them.
- **A group always has an owner,** and bridged people don't count towards the group limit (a big Matrix room couldn't be mirrored).
- **People's names come from their own server only.**
- **A direct call ends when one of the two hangs up,** also before their sound connected. The other was left alone in it. Groups go on until the last one leaves.
- **Joining a Matrix room can be picked up again.** If the join worked but reading the room failed, the room stayed without its name, members and encryption. The bridge now remembers unfinished joins.
- **Web: the Back button closes what is on top** (a dialog, a photo) before it leaves the chat (`web/src/lib/dialogs.ts`).
- **Web: a second caller during a call is shown quietly** with "Hang up and answer", and a call given up while the browser still asked for the microphone no longer starts anyway.
- **Web: search results and quotes always land on their message** (`askJump` in `web/src/lib/store.ts`), and the app is back within about 5 seconds of the server's return, where it could take 30.
- **The docs** start at `00-HOW-IT-WORKS.md`. XMPP moved out of the README to `13-XMPP.md`.
- **Known and left alone:** uploads sent at the same moment can go slightly over the quota; unpairing leaves connections already open to private addresses until they close; a household's bridge can change the name of a bridged person two people here both know.

## 2026-12-22: calls with XMPP apps (owner)
The owner asked for XMPP calls after calls between HFCP servers. Household XMPP apps first; spec §14.14; `internal/xmpp/jingle.go`, `internal/sfu/app.go`.
- **The server is the other end of every call**, so XMPP and HFCP apps mix freely, and what is written, pushed and allowed is the same code (`internal/api/xmpp_calls.go` uses the HTTP handlers).
- **Full ICE for these apps.** When the server calls an app, the app is the controlled side. Against ICE-lite, neither would choose a path.
- **The media port answers "which address do you see me at?"** This is the one part of STUN Homewren speaks, only on the port it has open anyway. The reason is privacy: Dino and Monal otherwise ask their makers' servers. Dino ignores private addresses, so on a LAN- or VPN-only server it still asks `stun.dino.im`. Conversations asks nobody.
- **mDNS stays off**, and names in candidates are refused.
- **Contacts on other XMPP servers use the same code.** Such a contact already is a session here (`remote.go`), so their app is one more app in the call. Every call an app here makes to such a contact now goes through the server too, where before the stanzas were passed on and the two apps talked directly. That way it rings and is logged in the HFCP apps, and the contact's app never learns where the household person's device is.
- **Their placeholder accounts may be in a call's media** (`signedIn` in `internal/store/calls_sfu.go`), though they count as disabled everywhere else.
- **Checked against the apps' source code, not yet against the apps.**

## 2026-12-22: calls between servers (owner)
The owner asked for calls between HFCP servers. Spec §12.11; migration 0043; `internal/sfu/link.go`, `internal/api/fed_calls.go`, `internal/store/fed_calls.go`.
- **Each person stays on their own server**, and each server has one media link to the call's host. Apps needed no change, and no phone ever learns another household's address.
- **Full ICE between servers**, on the media port that is already open. Either server being reachable is enough, so a household with only a VPN port open can call one with a public server. Neither reachable: the call fails after 30 seconds. Still no STUN or TURN.
- **The host owns the call**, as it owns messages. The others keep a copy and stop it themselves only when the host is gone.
- **Every packet names its track.** Slots are reused, and packets overtake the message that says who is in a slot. Without the mark, one person's sound could be shown, or later recorded, as another's.
- **Open-tier servers get public addresses only**, both ways: otherwise a stranger's offer could aim Homewren at the home network.
- **A server can't listen unseen.** The host sends media only while someone at the other end shows as in the call; the list of people is taken a few times a second at most, and a flood ends the link. (Review finding, with a test.)
- **mDNS is really off.** The setting meant to turn it off was the library's default, on, for every call since calls came: a lookup socket on the LAN, no traffic to anyone outside.
- **No recording yet** when someone in the call is on another server: their server would have to confirm for every device there. It is refused, never silently done.

## 2026-12-22: recording calls (owner)
The owner asked for "server side call recording with every client being given a ding notification + it being mentioned on screen". Spec §6.9 (Recording), §10.11; migrations 0041 and 0042; `internal/callrec`, `internal/sfu/recording.go`, `internal/api/recording.go`.

**Homewren records nobody whose device hasn't confirmed that it told them.** That is what it can enforce, and all it can. It doesn't know that a person heard or saw it: the tab may be muted, the volume at zero, notifications off, or the app modified. And anyone in a call can record on their own device, which no server can see or stop.
- **Every device confirms, or nothing is recorded.** Telling clients isn't enough: an old app ignores the message, a broken socket never gets it. So an app says on joining that it knows the notice, and answers each recording after the tone has sounded to its end, on the call's own output, and the mark shows. The media server lets sound through to the recorder only while every session has answered.
- **The gate is for the whole room, not per person.** When someone joins, everyone's sound stops being recorded until the newcomer has confirmed, usually after about a second. Otherwise a person could be talking to people whose half of the conversation is recorded without knowing it. The file has silence there.
- **A device that doesn't confirm ends the recording** (at once for an old app, after 10 seconds otherwise) instead of being kept out of the call: a call matters more than its recording.
- **A browser tab behind others confirms after the tone, with "● Recording" in its title.** People look at other tabs during a call. Demanding a visible page would let one of them block every recording, or push people to a client that says less.
- **A lost socket doesn't close the gate.** That device was told, and its app keeps the mark while it is offline. When it comes back it is told again and must confirm again, since the app may have restarted.
- **By phone, the bridge plays a tone,** again every 15 seconds, and confirms after the first one was sent. No confirmation, no recording. A transfer ends the recording, because the person who takes over wasn't told.
- **No recording by default, no "record everything", no hidden mode.** Someone presses the button each time. An admin can only take the button away (`call_recording`: anyone in the call, the person who started it, or off). On a phone line "the person who started it" is whoever answered here: the caller is outside and can't press anything, and otherwise nobody could record an incoming call.
- **The call never waits for its recording.** Packets go into a bounded queue, and the recorder decodes, mixes and writes on its own. With a slow disk the queue waits; if it overflows, the file has a gap and the call doesn't. A recorder that breaks ends the recording: everyone is told, and what there is is kept.
- **Starts are limited** (3 in a row, then one a minute per person), because each one sounds on every device.

**Who gets the file.**
- It is a message in the call's chat, sent as the person who started the recording: their upload, their quota, deleted by them or an owner like any message.
- **In a group, only people who were in the call can play it:** those with a confirmed session while it was recorded, as the media server saw it. Saying "I join" without connecting doesn't count. They are the ones who were told and who chose to speak in front of each other. Other members see that there is a recording, so it is no secret, and the server doesn't give them the file. Whoever was in the call can still send it on, as they could tell others what was said.
- **"Recorded" stays on the call's entry** in the chat when the file is deleted.
- Bridges never get the file: it is an `hfcp.recording` message, not a picture or voicemail to pass on by text.

**One mixed file: Ogg Opus, 32 kbit/s, mono.**
- Keeping each person's Opus as it came and mixing at playback costs no CPU, but no browser or phone plays such a set of files, and each client would need a mixer that lines them up. One file plays with the player the apps already have.
- `github.com/pion/opus` decodes and encodes, without cgo. Checked on real speech (v0.2.0) 51 s, several speakers: SILK, hybrid and CELT packets, mono and stereo, all decode without an error and match libopus (over 218 dB in stereo). With 5% of packets lost it conceals as well as the others tried. It is by the authors of the WebRTC library Homewren already uses. `gopus` and the transpiled or WebAssembly libopus versions decode equally well, but are much larger, or concealed losses badly.
- Its encoder is simpler than libopus and worse below 24 kbit/s. Average spectral distance from the original (lower is better): 3.2, 2.4, 1.9 and 1.4 dB at 16, 24, 32 and 48 kbit/s, against 3.0, 2.2, 2.3 and 1.7 dB for libopus. From 32 kbit/s it is as good, so that is the rate: 14 MB an hour.
- Ogg because it is only ever appended to: after a power cut the file plays up to its last second. It plays in Chrome and Firefox, on Android from 5, and in Safari from iOS 18.4 and macOS 15.4 (Apple's release notes). MP4 would play on older iPhones but needs an index written at the end.
- CPU, on one core of the development laptop (i7-9750H): recording a call between two people takes 1.2%, mostly encoding and one decoder per person who speaks (0.3 to 0.6% each). This is the recorder alone, in a benchmark; on a machine five times slower it would be about 6% of a core. It hasn't been measured on a small home server.
- **Phone calls in G.722 can't be recorded** (Homewren has no decoder for it); G.711 can. The phone bridge uses G.711 only.

**Limits:** 3 hours, the starter's upload quota, and 500 MB left on the disk (a full disk would stop the database). At a limit the recording stops, everyone is told, and what there is goes to the chat. The same after a crash: the next start finds the file and posts it.

This replaces "voicemail is the only thing ever recorded" (phone numbers, below) for calls someone chooses to record. The bridge itself still records only voicemail.

## 2026-12-22: voicemail for calls here (owner)
The owner asked for voicemail "both for in-platform calls and for VOIP numbers". Phone numbers had it (the bridge records); calls here now do too.
- **The caller's device records, not the server.** The person who speaks presses record, hears it back and sends it, so it is an ordinary audio message with a mark and needs no media machinery. The server only checks that the mark is true: the caller of that unanswered call, to someone who takes messages.
- **WAV, 16-bit, 16 kHz, mono.** Browsers' own recorders each write something else (WebM, Ogg or MP4), and not all of those play on every phone. WAV is written without a codec on every client and plays everywhere, iOS included. Three minutes is 5.8 MB, well under the upload limit, and the phone bridge's voicemail already is WAV.
- **Offered when it helps, not when it nags:** after a declined or unanswered call, and as a button while it rings (which is what helps when someone is away). A caller who hangs up isn't asked; the call's row in the chat still offers it.
- **One alert for the callee.** The voicemail joins the missed call's notification without a second sound.
- **People may turn it off** ("Voicemail" in settings). It is on by default, because anyone who can call can already send a message.

## 2026-12-22: phone numbers, fixes after a second review

| Problem | Decision |
|---|---|
| After a crash in a call the bridge couldn't start, so the call was never ended | The lines start by themselves, before and without Homewren. A server that refuses the bridge stops it only once the phone company has confirmed every hangup. Tested by killing the bridge in a call, with Homewren up, down, refusing and answering nonsense; the bridge's types are checked against a real Homewren |
| Robocalls kept real calls from ringing | Ringing and only-logged calls have separate limits in Homewren (spec §10.11). The bridge logs missed calls from a queue on disk, waits while a call is about to ring, and merges one number's calls within ten minutes. The entry doesn't say how many there were |
| A cut-short write made the state file unreadable | It is taken back before the next one. A damaged file is read as far as possible, a copy is kept, and the owner is told, above all when a call may be among what is lost |
| Session timers cut healthy calls | If nobody is named, whoever asked for the timer refreshes. If the other side should and doesn't, the bridge does. A timer that runs out ends a call only after 30 s without audio |
| One note for every refused text | One a day for each reason |
| Usage dated ahead by a wrong clock counted until that date | It is moved to today and counts once |

## 2026-12-22: phone numbers, fixes after an independent review

| Problem | Decision |
|---|---|
| A hangup during an outage was tried once | Each call is written down before it is connected; the hangup is repeated until the provider confirms it, for a day, over restarts. Session timers of 3 minutes are asked for. The rest is the provider's limits, and the README says which to set |
| One text the server refused blocked the line | Permanent refusals are skipped with a record and a note to the owner (once a day for declined senders); temporary ones are tried again without holding up other people's texts |
| Telnyx's two logs hid each other's failures | One cursor for each list; a text listed but not handed out yet is asked for again for a day, then reported |
| Daily minutes were counted at the end of a call | Paid for a minute ahead, on disk. Days still to come count too, so setting the clock back gives nothing |
| VoIP.ms's times have no zone | They no longer decide what is new; only ids do. Time zones are built into the program |
| Strangers could run up the bill | Daily caps for incoming and voicemail minutes; one call slot is kept for calling out |
| "Not whom they call" wasn't true | Said as it is, to the person too. The bridge's call list has no addresses, and its feed drops them once a call that isn't the owner's is over |
| Calls from people held as requests vanished | A missed call and voicemail in the requests; nothing rings |
| Expensive numbers got through | Service, carrier-billed, satellite and known paid ranges need `allow_premium` or their own prefix; `allow_international` doesn't open them. No list of these is complete |

## 2026-12-22: local access, fixes after an independent review
Eight findings, all confirmed. Spec §4.1, §5.4, §8.
- **The clock doesn't decide any more.** A server without a battery clock comes back from a power cut with an old date, and was unreachable just when local access is needed. A statement is current when its binding is this connection's, when it signs the client's nonce (`GET /tls-binding?nonce=`, `nonce_sig`), or, at a pinned address, when the phone already knew the certificate. The browser uses the nonce. `sig` is unchanged, so older apps and servers still work with each other, with the clock check. Chosen over a looser limit, which would have to be years.
- **Calls ring by the server's clock.** Apps compared `started_at` with their own time and stayed silent when the server was more than 45 seconds behind. `now` in `/sync` and beside events fixes that.
- **The local certificate names nothing.** It listed every LAN and VPN address the machine ever had, for anyone who connected. Without names there is nothing to leak or to prune, and it no longer changes with the addresses, so browsers accept it once. The price: it can't be installed as a trusted certificate; `HOMEWREN_LOCAL_CERT` is for that. It isn't replaced for being "not yet valid" either.
- **The local listener closes connections to addresses it doesn't hand out**, such as the machine's public IPv6 address.
- **A pairing link is only an address.** Any web page can open one. The app shows the host and asks before contacting it, and the person compares the code as usual. A code pasted into the app still counts as checked.
- **Whose VPN is it?** Names are checked against the third-party list, by server and clients. An address in `100.64.0.0/10` that nothing explains is "an unknown VPN" and amber. A VPN of one's own in that range stays green when Homewren sees its interface, or with `HOMEWREN_LOCAL_VPN=own`.
- **The address someone signed in at stays**, also when the server doesn't list it, and the public one is adopted all the same.
- **An operator's certificate with a new key** no longer locks phones out: they check the server's long-term key at that address, as at a first sign-in. Chosen over publishing the next key ahead, which needs the operator to have it before the renewal.
- **Browsers:** "compared" is forgotten when the certificate changes, and only a statement signed by the server counts as the public address working.

## 2026-12-22: phone numbers through a bridge; lines, transfers and voicemail (owner)
The owner asked for real phone numbers at "Telnyx Twilio VOIPms" for calls and texts in Canada and the US, as "a bridge since its not gonna be part of the core"; for one number that one person owns and others can call from ("theres one american number that I use and my dad might occassionally make or get calls to or from friends there"); for voicemail; and for all of it to work without STUN/TURN, and later with only a VPN port open. Spec §10.11, §6.5, §6.9, §10.4; migrations 0030, 0031; `homewren-bridges/phone`; docs/06.
- **The core got one generic capability, no phone code:** a bridge may carry calls when an admin allows it (`allow_calls`), names its lines, reports what the far side does, and joins only the calls in its own portals. SIP, texting APIs, prices and voicemail are the bridge's.
- **No open ports is the main mode.** Registration for calls, polling for texts. Twilio's Elastic trunks can't deliver calls that way, so its preset is a SIP Domain. Telnyx documents no way to list received texts; the bridge reads two of its logs, which is inferred and must be tried on a real account.
- **A line has one owner. Only an admin lets others call from it; the owner may take them off.** Sharing a number costs money and speaks in the owner's name, so it isn't the owner's alone to hand out. Those people have chats of their own with the same number; nothing of the owner's is shared.
- **Transfers happen at home, without SIP REFER.** The provider sees one unchanged call, so it works the same at every provider and a call nobody takes can always come back.
- **Busy means voicemail,** not call waiting: a second ringing call inside the first would need a hold-and-swap screen in every app. Calls by other people on the same line still work at the same time (2 by default).
- **Only G.711 on the phone side** (PCMU, PCMA), passed through Homewren's SFU unchanged. Every provider and browser has it, and the bridge needs no codec library or CGO. SRTP with AES_CM_128_HMAC_SHA1_80 only.
- **Encryption to the provider is required;** a line can turn it off in the config, with a warning at every start. The lock is red either way.
- **Voicemail is the only thing ever recorded.** The bundled greeting is tones, because a computer voice would need a hosted service; people are told to record one that says a message is being recorded.
- **`undelivered` on messages.** A bridge's `failed` report was an event that passed; now the sender still sees why later.
- **Emergency numbers are refused,** with a text that says to use a mobile or landline.
- **The external Matrix gateway left the bridges repo;** it is built into Homewren.

## 2026-12-21: built-in Matrix bridge, fixes after an independent review
Sixteen findings, all confirmed. Spec §10.10; migration 0019; tests in `internal/bridges/matrix/{hostile,isolation,delivery,importer}_test.go`, `internal/api/builtin_test.go`, `internal/bridgehost`.
- **Encryption state is per account, in schemas of its own.** Several of mautrix's tables (room members, room state, devices, cross-signing keys, message indexes) have no account column, so accounts shared them, and one account's homeserver could add recipients to another's rooms. Each bridge now has two schemas, `bridge_matrix_<hash of its id>_a` and `_b`: one holds the running device, the other lets a new login prepare its keys beside it. Chosen over adding a key to every table, which would mean patching each mautrix query and again at each update. Cost: about 20 small tables an account. One limit of 32 connections covers all accounts, and idle accounts hold none. Deleting a bridge drops its schemas. Homewren creates them, because the worker's role may not.
- **A fault stays with its account.** Sync responses are cleaned of nulls and impossible IDs, each account's goroutines recover, including those mautrix starts (a small patch), and the account backs off with an error note. An event that panics is skipped rather than retried for ever. Responses are capped at 128 MiB.
- **Login, then swap.** A new login runs beside the old device; the old one is signed out only after the new one is saved. A logout the homeserver doesn't confirm is an error and the bridge keeps running. Deleting a bridge signs out if it can and forgets either way.
- **Homewren starts without them.** If built-in bridges can't be set up, Homewren logs it, admins see the reason in Settings › Bridges, and everything else runs. A database error while reading a saved login is retried and no longer says "log in again".
- **Sending.** The full member list is fetched before the first encryption in a room, and a room key made for a partial list is dropped. Files after the first are retried or reported, never dropped quietly. A file whose key came late is a new message, because an edit can't add a file.
- **https on every hop.** Redirects to `http://` are refused.
- **Moving a gateway (`homewren bridge-import matrix`).** The import holds the gateway's own lock, is one transaction, and replaces the gateway's state file with a note it can't parse, so the old program refuses to start. (Removing the file would make it start empty.) `-undo` puts it back while the built-in bridge hasn't run. The import needs the network to be off for that person. The crypto database URL comes from `HOMEWREN_IMPORT_CRYPTO_DB` or a file; the `-crypto-db` flag and `bridge matrix -db` are gone, because arguments are readable by every user of the machine. Steps: docs/11-MATRIX-CUTOVER.md.
- **Shared tables dropped.** Migration 0019 removes the old shared encryption tables. No release had them; a development install with a built-in Matrix login must log in again.

## 2026-12-21: local access, for when the internet is down (owner)
The owner said: "I want this to be usable in a situation where the internet is out then the devices should still be able to connect to the server through a local URL and be able to do communications", "if the internet is down then federation can be down but local access shouldnt be", "allow for self signed certificates for local access + clients ALSO work with public URL cert but this is another option", and later that everything will go through a VPN with nothing else forwarded. Spec §4.1 (new), §5.4, §6.9; guide in docs/12-LOCAL-ACCESS.md.
- **One server key, several addresses.** The long-term Ed25519 key is the identity. `GET /addresses` (signed-in people only) lists the local ones; they never appear in an answer that needs no token, because they describe someone's home.
- **Two options, both off by default.** `HOMEWREN_LOCAL_LISTEN`: Homewren's own TLS 1.3 listener with a self-signed certificate whose key never changes by itself. `HOMEWREN_LOCAL_PROXY`: the normal name and certificate at a local IP address.
- **No "accept anyway".** A phone trusts a self-signed certificate only by its public key: learned over a connection it already trusts, from a pairing code, or after a person compared the server's code. No token goes to a local address before it has proved the key there. An address that fails is left alone, since the same private IP is another device on another network.
- **Browsers are weaker, and say so.** They can't pin or see a certificate, so the person accepts it in a tab, and the lock is amber there unless they say they compared it. A router DNS record for the public name is the better way.
- **A VPN address is an ordinary address.** No public address is needed, the first sign-in included. A VPN of one's own leaves the lock alone; Tailscale, NetBird and ZeroTier addresses carry `via` and show amber.
- **Wi-Fi first, then the VPN.** The Android app keeps a Wi-Fi network without internet and binds its sockets to it. When a VPN forbids that, the app says so; the guide says which VPN settings avoid it.
- **Remote sends fail at once** (`federation.unavailable`) when the other server was just found unreachable, so an outage never slows chats at home.

## 2026-12-21: status shown on other servers and networks, over a yellow lock or better (owner)
The owner said: "Yes itll mirror onto any external service of any kind where the lock is yellow or better". This replaces "presence within the platform" and "inbound only" from 2026-12-15 (both below). Spec §6.12, §10.3, §12.10, §14.3, §14.10, §14.13.
- **One policy, in one place.** `store.StatusSharing` decides from the conversations, contact rules and locks as they are now; `internal/mirror` sends. The connection's lock and the conversation's lock must both be yellow or better, the chat accepted on both sides, the contact let in by the person's rules, and the person's switch on (`users.share_status`, migration 0035, on by default). Anything unknown counts as no.
- **Invisible never leaks.** What goes out is one word (online, idle, dnd, offline). Invisible and really offline are the same word outside, also in answer to a probe or a query. No last seen, no phone mark, no status text, no resource. A person's own settings list says where it goes and why not (`GET /me/status-sharing`).
- **When it stops, "offline" once.** Lock worsened, switch off, chat ended, blocked, peer paused: whoever was told is told offline, retried for an hour if their server is away, then nothing.
- **HFCP servers** get it by a signed `POST /fed/presence`, only when paired and only if they list the feature `presence`. The receiver keeps it in memory for 10 minutes and shows it only to people who share an accepted chat.
- **XMPP contacts elsewhere** now see the combined presence from the resource `hfcp` instead of whatever one XMPP app sent. That closes the open question from 2026-12-15: an app's own presence (its resource, priority and status text) no longer leaves. Requests from outside to an app's full address are refused unless the sender may see the person as present, since an answer would show they are there.
- **Gateways** (XEP-0114) follow the lock too: an amber or red one (Telegram, for example) no longer gets its owner's presence at all. A gateway that signs in to its network only when it sees the owner online may need its own setting for that.
- **Matrix** shows presence to everyone in every shared room, and the homeserver decides who, so the whole network is judged at once: one portal with an amber or red lock, or any joined room with a listed server in it, keeps the account offline. online is `online`; idle and dnd are `unavailable` (Matrix has nothing closer). The homeserver itself adds `last_active_ago` to what it shows; the gateway can't turn that off, and it only says when the state was last set. A crash is cleaned up at the next start.
- **Discord** stays inbound only: its lock is red. The Discord bridge now reports people's status when the bot has the optional Presence Intent.
- **Not done:** XMPP contacts' presence in HFCP apps (XMPP apps show it); a server upgraded to take statuses is noticed at the next `/fed/info` refresh (up to 6 hours).

## 2026-12-15: no compliance machinery (owner)
The owner said: "the app wont include compliance for any bullshit rules that governments may enforce - its open enough for people to build out what they want with the available APIs but none will be provided with the app itself (as in compliance is the job of the sysadmin and the devs do not take any part or liability in it)".
- **Never shipped:** content or client-side scanning, lawful-intercept hooks or key escrow, ID or age verification, mandated retention or logging, reporting to authorities, geo-blocking. Features whose purpose is compliance are declined even when optional.
- **Operators:** the bot, bridge and admin APIs stay general enough for an operator to add whatever their jurisdiction requires, outside this project. Compliance is the operator's responsibility; the AGPL's no-warranty and no-liability terms apply.
- Same stance as "a secure channel, not a wiretap": built-in compliance machinery is a wiretap waiting to be switched on.
- **Parental controls are wanted, and aren't compliance.** The owner: "It WILL come with good parental controls and other things that are more of a 'as a former child this would be good to have for children' but none are compliance as they will mostly be account restrictions rather than logging (admin can see the full db anyway so theres that)". They restrict an account (who can contact the child, reach, bridges, federation, calls, quiet hours); they don't log or report.

## 2026-12-15: Matrix built into Homewren (owner)
The owner said: "I thought the goal was to integrate the bridges into the main server? At least do it for matrix first everything else can be external for now", and earlier: "bridges need to be enabled by admin and are all disabled by default with the option to either disable enable or per user enable", bots and accounts "per person", "the idea is for all the inbuilt bridges to be multi user compatible where it tries to avoid unnecessary resource use". Standing rule: one binary, "libraries yes, other servers no". Spec §5.4, §10 intro, §10.1, §10.3, §10.8, §10.10, §6.12, §9.
- **Compiled in, run apart.** `internal/bridges/matrix` (the former `homewren-bridges/matrix` gateway, moved) and `internal/bridgehost`. Homewren starts one worker per built-in network as a copy of its own binary (`homewren bridge-worker matrix`, hidden), supervised: restarted with backoff (1 s to 1 min), paused after 5 crashes in 10 minutes until an admin restarts it, stopped after a minute with nobody to run, killed with Homewren (`Pdeathsig`), `nice` 5, `GOMEMLIMIT` 512 MiB. A crash in Matrix code (goolm, mautrix) can't take Homewren down, and Homewren stays the only server program. The worker talks to Homewren only through the §10 bridge API over a Unix socket in `HOMEWREN_DATA_DIR/run` (0700/0600), never through Homewren's tables; requests on that socket count as secure and skip the bridge rate budget (the load test's finding), and only built-in bridges' tokens work on it. `homewren bridge matrix --hfcp-url …` runs the same code as an external bridge.
- **One worker, many people.** Each person has their own bridge record, Matrix device, client, encryption store and sync loop; HTTP and database pools are shared. Per-room locks keep a conversation in order while rooms and conversations run in parallel (load-test findings).
- **Pure Go encryption.** mautrix-go v0.33.0 (MPL-2.0, compatible with AGPL, docs/07) with goolm instead of libolm, so `CGO_ENABLED=0` still builds one static binary. A trimmed copy lives in `third_party/mautrix` with three small patches (goolm always on; the litestream/sqlite import removed; key-wait timeouts exported for tests), described in `third_party/mautrix/HOMEWREN-PATCHES.md`.
- **Its own schema.** State and the Olm/Megolm store live in Postgres schema `bridge_matrix` (migration 0018), reached with a restricted role `<db>_bridge_matrix` that owns only that schema when Homewren may create roles (else Homewren's own login with `search_path=bridge_matrix`). mautrix runs its own upgrades for its crypto and state tables there: the one exception to "numbered SQL migrations only" (CLAUDE.md), because those tables are mautrix's format and must follow its version. Its tables are keyed by bridge id.
- **Admin switch per network:** off (default), everyone, or chosen people (`builtin_networks`, `builtin_network_people`, migration 0017). Turning someone off stops their account but keeps its login, shown as paused. Refused-host approval still applies (matrix.org needs it; an admin's own setup approves it).
- **Setup in the apps, never in chat.** Settings › Bridges › Matrix (built in): Matrix ID (or homeserver), password, optional recovery key or passphrase; re-login, log out, delete. The password lives in one request and the worker's memory. The bridge's chat commands are help and status only; "login" in chat answers with a pointer to the form and a warning to delete that message. Secrets (access token, pickle key) are sealed with `HOMEWREN_DATA_DIR/bridges.key` (AES-GCM, 0600, bound to the bridge id and field), never logged.
- **Scoped outbound.** Every connection a built-in bridge makes goes through one dialer that resolves names itself, checks §5.4, and allows only the hosts in that person's bridge `reaches` (refused middleman hosts such as matrix.org only with approval; compromised never; no loopback, link-local or multicast outside test mode); no proxy from the environment, TLS 1.2+. No `http.DefaultClient` or `net.Dial` in the bridge packages (a test checks the source). Spec §5.4 "the server itself never does" and §10 "the server never connects out" now name built-in bridges as the bounded exception.
- **Production review fixes.** Catch-up after gaps (below); undecryptable events become a placeholder that turns into the message when the key arrives; the sync position isn't saved past an event waiting for a key (up to 10 minutes); `https://` homeservers only (loopback in test mode); crypto always on, logged at start-up, the worker refuses to start without goolm; state in Postgres.
- **Catch-up window** (owner: "make sure it can check for them up to a certain amount of configured time in the past"). After any gap, the bridge pages back each portal's limited timeline to the last event it handled, no further than `catchup_max_age` (default 72 h) and `catchup_max_events` a room (default 1000), both admin settings per network. When it stops early it posts one notice in the portal ("Some Matrix messages from … to … weren't brought over (catch-up limit)"), as the bridge's own user, once. While Homewren is down, the Matrix sync position isn't advanced, so nothing is lost however long it lasts. Spec §10.8 makes this a SHOULD for every bridge.
- **Presence pass-through, inbound only** (owner: "see if you can pass through online status"). `PUT /bridge/users/{addr}/presence` (any bridge): kept in memory, gone after 10 minutes without a repeat or when the bridge stops; shown to the bridge's owner and household members who share a portal with that person; never to other servers. Matrix `online`/`unavailable`/`offline` map to online/idle/offline; homeservers with presence off send nothing and the apps show nothing. Nothing about HFCP people goes to Matrix (the device syncs with presence offline). This replaces "bridged people have no presence" from the presence decision below.
- **Moving the live install.** `homewren bridge-import matrix` copies an external gateway's JSON state and its crypto database into `bridge_matrix`, keeping the device (no new login).

## 2026-12-15: presence within the platform, Discord's model (owner)
The owner said: "next up is state (online, away / afk, dnd, offline like discord) which for now is within the platform only", then asked for "mobile online" as a separate state, and for bridged accounts to leave the People lists.
- **States** (spec §6.12): online, idle ("Away", automatic after 10 minutes without input on every device, or when every device is in the background), do not disturb, invisible (shown as offline), offline. Online adds `mobile` when only phones are in use. No "last seen", ever.
- **Stored status** per account (`user_status`, migration 0016): automatic, idle, dnd or invisible, with an optional expiry. Live presence is in memory only (`hub.Presence`) and travels as ephemeral events, debounced, only to sockets that sent a presence op: nothing per message, nothing in the event log.
- **Visibility: the household**, the rule the directory and the XMPP roster already use: every person on this server sees every other. Never other HFCP servers, XMPP servers, bridges, bridged people or bots. Bridges' own users show only to their owner (running or not, and `connected` on the Bridge object).
- **Do not disturb:** pushes still go, marked `quiet: true` with normal urgency, so phones sync without notifying or ringing; calls appear in the app instead; mentions still count.
- **XMPP:** a session is a device (`away`/`xa` idle, `dnd`, CSI inactive idle, unavailable hides it); XMPP apps here see the combined presence from the resource `hfcp`. Contacts on other XMPP servers keep getting an XMPP app's own presence as before, `unavailable` while invisible; HFCP apps' state never leaves. Open question for the owner: stop presence to remote XMPP contacts entirely.
- **People lists:** `GET /users` no longer lists a person's own bridges' users, and `GET /admin/users` lists only people and bots; bridged people and bridge accounts live in Settings › Bridges and Admin › Bridges.
- **Indicator colours:** online (and on phone) is green, as the owner asked ("online should be green not blue"): #1A8A3E light, #4CC27A dark. The indicators are told apart from the lock greens by shape (a dot or phone glyph on an avatar, against a lock icon in a pill). Away is violet, do not disturb is a barred disc, offline is a hollow ring.

## 2026-12-15: one bridge, one owner; bridged addresses are net/id (owner)
The owner said: "the bridges need to be one per user so they are installed and set up for one user only and then it can actually work securely and for the create chat thing it should just allow special search so smth like discord/channel_id or matrix/username or whatsapp/phone_number so the / is special here and that binding is taken by the bridge. We could in the future add support for many to many bridges but make it one local user only … the usernames can also follow the same thing where instead of 2 letter underscore its app code / username (wherein since / cant be used in usernames there can never be a problem)", and then: "the bridges are called *platform/local_username (again characters not normally allowed to prevent collisions)". Later, for Discord: "DMs with the bot if possible as well". This replaces the address-range model (admin-registered bridges owning a prefix such as `mx.`, acting for every person who allowed them). Spec §3.1, §3.2, §6.10, §10 (rewritten), §14.3, §14.13; schemas `bridge`, `user`, `conversation`, new `bridge-open`.
- **One owner.** A person sets up their own bridge (`POST /me/bridges`), or an admin does it for a named person (`POST /admin/bridges {owner}`). At most one per owner and network. Its token acts only as its owner (portal actions) or as bridged people of its network, and only in its own portals while the owner is a current, unheld member; it sees nothing else of the household (feed, sync, lists, reads, search). Grants (`PUT /me/bridges/{id}`, `bridge_grants`, `bridge.link`) are gone. Many-to-many bridges are future work (§10 intro).
- **Approval.** A bridge reaching a refused host (§5.4) needs an admin (`allow_refused`); until then it is `needs_approval` and its token gets `bridge.pending`. An admin's own creation approves it (the admin confirmation pattern), and an owner changing `reaches` needs approval again.
- **Addresses.** Bridged people are `<net>/<id>` (Matrix IDs without the `@`: `matrix/bob:matrix.org`), shared server-wide per network, with `remote_id` unique per network; a bridge's own user is `*<net>/<owner>` (`*discord/alice`). Usernames never contain `/` or `*`, so neither collides with a person. `%2F` carries the `/` in a path segment; XMPP escapes with XEP-0106 (`matrix\2fbob\3amatrix.org@…`). Bridged people stay unreachable from federation and XMPP server-to-server (§6.11).
- **Starting a chat.** Typing `net/…` in New chat: lookup names the person's bridge, its name and the lock a new portal starts with (`bridge.none` / `bridge.pending` / `bridge.offline` / `reach.denied` otherwise); `POST /conversations {target}` writes `bridge.open` to the bridge's feed, and the bridge answers `POST /bridge/opens/{id}` with the portal or an error (`bridge.not_found`, `bridge.not_allowed`, `bridge.unreachable`, `reach.denied`, `bad_request`) within 20 seconds (`bridge.offline` after). The owner's contact rules for the network still apply. Discord: a channel ID links a channel; a user ID opens a DM with the bot, and a DM to the bot from someone on Discord becomes a direct portal answering an invitation (the owner's contact rules decide).
- **Labelled relay.** Other household members may be in the owner's group portals only when the bridge declares `relays_household`; their messages go out through the owner's account labelled with their name (Discord: the webhook's username; Matrix: `**Name**: text`). The old "has no linked Matrix account" refusal is gone. In Discord DMs the owner's messages go out plain through the bot.
- **XMPP components** follow the same model: one owner; a gateway works only for its owner while their reach is `open` (lowering it makes the gateway forget them at once); `bridge.open` opens a direct portal with the gateway contact.
- **Migration 0015.** Existing bridges count as approved. A bridge with exactly one granting person gets them as owner; with none or several (or a second bridge for the same owner and network) it is paused without an owner, with a note for an admin (`PATCH /admin/bridges/{id} {owner, disabled: false}`). Own users become `*<net>/<owner>` (`*<net>/!<id>` without one); `mx.…`, `dc.…` people become `matrix/…`, `discord/…`, a second person with the same address keeping `~2`. The Matrix gateway renames its cached addresses the same way on load.
- **Messages for people** about bridges are full sentences naming the network ("Matrix") and pointing to Settings › Bridges; Bridge objects carry `level` (the lock a new portal starts with), and `conv.bridges[]` carries `relays_household` (for the web and Android apps, main's request).
- **Tests.** Homewren: B1–B25 (`internal/api/bridges_test.go`, `bridges_owner_test.go`, including owner scoping, shared identity across two owners, `%2F`, open-chat and its errors, lookup, labelled relay, approval and the migration), SEC1/SEC2 updates, XC1–XC12 for one owner, `TestXEscBridgedJIDs`. Bridges: `homewren-bridges/{discord,matrix,loopback}` and the conformance suite (open-chat, owner scoping, labelled relay, refusing `/` and `*` usernames).

## 2026-12-15: matrix.org is treated like Signal (owner)
The owner said: "allow matrix.org with the same risk level as signal", and the standing rule behind it: "one company run stuff is allowed if e2ee, orange; if it isn't then red". This supersedes the 2026-12-14 decision that "matrix.org stays yellow" (the `federated-hosted` category below), and the Matrix gateway's rule that "accounts on matrix.org are refused". Spec §5.4 and §10.4, §10.7; list `2026-12-15.1`.
- **The list.** `matrix.org` (and every subdomain, as before) moves into `platforms-e2ee` with Signal, Wire and Threema: refused, level `middleman` (amber). The `federated-hosted` category and the lock level `platform` for a refused category are gone from the list, `internal/thirdparty`, `internal/store` and the web client's labels. Homewren still never contacts matrix.org. The web and Android apps bundle `spec/third-party-hosts.json` at build time, so they follow without code changes.
- **Accounts.** A household member's Matrix account may live on a refused host whose level is `middleman` (one company, end-to-end encrypted). Hosts at `compromised` (platforms that can read their chats, big tech) stay refused, and so does an entry whose category Homewren's list doesn't describe, or no list at all (fail closed). `HCPM_ALLOWED_HOMESERVERS` still narrows it. The account's homeserver is in the lock twice over: in the bridge's `reaches`, and in the portal's `servers`, which the gateway now always fills with the owner's own server.
- **Unencrypted rooms are red.** `PUT /bridge/conversations/{id}/servers` also takes `{servers, encrypted}` (a bare list still works and leaves `encrypted` unsaid). Homewren stores it per portal (`conversations.bridge_encrypted`, migration 0014) and returns it on the portal's `bridges` entry. In a portal reported `encrypted: false`, every `platforms-e2ee` host in the lock, the bridge's `reaches` and the room's servers alike, is `compromised`. A federated bridge's portal that hasn't said is treated as unencrypted (fail closed: Matrix chooses encryption per room); a centralised bridge's portal keeps the category's level, since Signal always encrypts. Conversations that aren't portals keep the list's level. The gateway reports the room's `m.room.encryption` state with its servers, and again when it changes.
- **Why a field and not a host.** §10 had no per-portal encryption signal. Listing the account's homeserver as a decrypting host would have needed a fake `reaches` entry per room, and `reaches` is per bridge, not per room. One optional field on the call that already describes the portal's remote side is the smallest change.
- **Tests.** Homewren: `TestSEC2_PortalServerLevels` (matrix.org as a contact's server: amber encrypted, red unencrypted or unsaid), `TestSEC2_MatrixOrgAccountLock` (a matrix.org account: amber in an encrypted room, red in an unencrypted one, with `conv.updated`), `TestSEC2_MatrixOrgLikeSignal` in `internal/thirdparty`. Gateway: `TestAccountRules` (matrix.org allowed; `discord.com`, big tech and an unknown category refused; the allow list still narrows), `TestPortalReportsEncryption`.

## 2026-12-15: a test-mode server on loopback shows as secure (owner)
The owner asked: "give it an exception where if the server url is 127.0.0.1 or localhost it treats it as fully secure", and then narrowed it: "the localhost thing should still require the allow insecure flag it mostly just shows the same thing as secure for testing other features". Spec §5.4, "Loopback test-mode display exception".
- **What it does.** In both apps, a server that announces test mode (`"insecure": true`, from `-insecure-plaintext-for-testing`) and is reached at a loopback address shows like a normal secure connection: the green lock, no red test-mode banner, no "not encrypted" line, and no red from the TLS-binding check (there is no TLS to check). It exists so that other features can be tested without the red test-mode treatment in the way. It is a testing aid, not a security claim.
- **Why loopback.** Loopback traffic never leaves the device. On a phone, `adb reverse` carries it over the USB cable to the laptop's Homewren (android/TESTING_ON_PHONE.md, option (b)). Browsers treat localhost as a secure context for the same reason.
- **What counts.** The host after parsing the URL, matched exactly: `localhost`, `127.0.0.0/8` and `::1` (`[::1]`). The discovery `api` must be on loopback too (or https). Never `*.localhost` (a resolver may send it to DNS), `0.0.0.0`, look-alike names (`localhost.evil.com`, `127.0.0.1.nip.io`) or a URL with userinfo (`user@localhost@evil`).
- **What doesn't change.** The server: plain HTTP still needs the flag. Plain HTTP anywhere else, LAN addresses such as `192.168.x.x` included, keeps the red test-mode treatment, and so does a loopback server that doesn't announce test mode. Every other reason a lock drops still applies: third parties, refusals, an untrusted or unencrypted media server elsewhere, federation parties, bridges and conversation levels. The Android release build still refuses http entirely (no `domain-config` for localhost), so only the debug build can use it.
- **Code.** Web: `isLoopbackHost`, `isLoopbackUrl`, `testModeWaived` and `connectionSecure` in `web/src/lib/security.ts` (tests: `web/test/loopback.test.ts`). Android: `core/.../net/Loopback.kt`, used by `SecurityLock.of` and `TlsBinding.check` (tests: `LoopbackTest`), with the banner and sign-in screen in `screens/`.

The owner's rule, in their words: "I thought we handled all the calls in house as well without another server? We can use libraries but not other servers or things for this everything has to be in the single server binary that was the whole point". Supersedes the "Calls" row of the domains decision below (LiveKit as a sidecar) and the Phase 1 wording "LiveKit sidecar".
- **Homewren is the media server.** `internal/sfu` is a selective forwarding unit built on Pion WebRTC (`pion/webrtc/v4`, MIT, pure Go): no cgo, the binary stays static. No LiveKit, no separate media, STUN or TURN server, no sidecar. `docker-compose.yml` loses the LiveKit service and Caddy's media port; Homewren publishes UDP 7882 and TCP 7881 itself.
- **Calls profile v2 (spec §6.9).** `media` is `{"v": 2, "ice_servers": []}`, with no token; discovery's `calls` is `{v, udp, tcp}`. Media is negotiated on the HFCP WebSocket (`call.join`/`answer`/`candidate`/`mute`/`leave` up; `call.offer`/`roster`/`speakers`/`closed` down). The server always offers: mids 0, 1 and 2 are what the device sends (mic, camera, screen, filled with `replaceTrack`), the rest are other people's tracks, named by a `tracks` map from mid to `{device, addr, source}`; mids are reused without renegotiating when people leave. Version 1 (LiveKit tokens) is withdrawn rather than kept alongside.
- **Transport.** ICE-lite, host candidates only, at `HOMEWREN_MEDIA_IPS` (default: the machine's IPv4 addresses; Homewren has no STUN, so a public address must be configured), one UDP port shared by every call, optional ICE over TCP. DTLS-SRTP ends at Homewren, the trusted end, as messages do. Opus and VP8 only. NACK, RTCP reports, TWCC, REMB (aimed at each sender, lowered for lossy receivers), PLI forwarding with a 500 ms limit, and VP8 keyframe gating when a slot changes source.
- **Presence from the media connections**, not polling: a device counts once its ICE and DTLS are up. The store's call logic (ringing, decline, missed, one call per conversation, the `hfcp.call` log message, unread rules) is unchanged; `ObserveCall` is fed from the SFU. A 1 s sweep handles the 45 s ring and 10 s empty-call deadlines and drops the media of people no longer allowed (left, removed, held, disabled, device signed out). Calls left over at startup end as `failed` (answered) or `missed`.
- **Limits.** 12 sessions per call, 4 per user, 64 in all (`HOMEWREN_CALL_MAX_PARTICIPANTS`, `HOMEWREN_MEDIA_MAX_SESSIONS`); per-track token buckets (audio 200 kbit/s, camera 2.5 Mbit/s, screen 4 Mbit/s); SDP ≤ 64 KiB, ≤ 32 trickled candidates, 20 call ops a second per socket.
- **Clients.** The web client uses the browser's own `RTCPeerConnection` (`livekit-client` removed); the Android app uses the plain WebRTC library `io.github.webrtc-sdk:android` (BSD-3, no Google services; `livekit-android`, its audio switch and the build-time STUN patch removed). Both pass an empty ICE server list, and the web guard empties any list it sees.
- **Packaging** (owner): Postgres and the TLS reverse proxy are the host's or sysadmin's business for now, and Docker Compose packaging comes later. Signalling works directly or behind a reverse proxy (it's the API's WebSocket); media always goes straight to Homewren's media ports.
- **Measured:** a 3-person browser video call costs Homewren about 7% of one core and ~48 MiB RSS (docs/10-PERFORMANCE.md).

## 2026-12-14: security review fixes, part 2: bridges, components, third parties and bots (review, owner)
The rest of the security review. Spec §5.4, §10.7, §11.3, §11.7 and §14.13, and §6.11 applied to bridges, components and bots. Tests: `TestSEC2…` in `internal/api/sec2_test.go`, `internal/api/proxy_internal_test.go`, `internal/xmpp/sec2_test.go`, `internal/thirdparty`, `internal/tlsbind`, `internal/sealed` and the Android `SecurityLockTest`.

**Locks never look better than reality.**
- A bridged federated room names each remote server at the level of the list entry it falls under (M1): `discord.com`, `slack.com` and other refused hosts are red, `signal.org` amber. Before, any refused server showed yellow.
- *(Superseded on 2026-12-15: matrix.org is now `platforms-e2ee`, amber, like Signal.)* matrix.org moves from `platforms` to a new refused category, `federated-hosted`, at level `platform` (yellow). This is the one exception to "a one-company platform whose chats aren't end-to-end encrypted by default is red": it is a server of a federated network that people chose, and its rooms are usually encrypted. The owner can move it back to red by changing that one entry.
- Admin entries never soften the built-in list (M9). A stricter built-in entry on the host or a parent domain wins, the server refuses to store a softer one (`forbidden`), and an unknown category refuses. Hosts are matched after IDNA (NFKC, the Unicode dots, `xn--` labels).
- Proxy headers count only on signed-in requests, and only when two devices, or one device repeatedly, came through the proxy within the hour (M8). Before, any unauthenticated request with `Cf-Ray` turned every lock red for an hour. `deploy/Caddyfile` strips them, and a CDN in front of Caddy is caught by the TLS-binding check.
- The TLS-binding check fails closed once a key is pinned (M10, server and Android). A stripped or invalid signature, another host, a clock more than 5 minutes off, `server` over TLS 1.2 or without a binding, `proxy` without pins, and `none` over TLS are all red. The client now checks the signed `host` and `time` it used to ignore. **Behaviour change:** a server behind its own proxy must publish the proxy's pins (`HOMEWREN_TLS_PROXY_CERT`), or every lock is red. The compose file now mounts Caddy's certificate for that.
- Sealed padding: a message near the size limit pads to the top bucket, so lengths near the cap aren't exact (LOW).

**XMPP components (Slidge gateways).**
- A gateway's invitation is judged by the person's contact rules (M5). Allowed, the server joins; `requests`, the portal waits in Requests and the server joins only after they accept; `refuse`, nothing. A room's messages alone never make a portal.
- Taking back a grant stops relay at once (M6). The gateway gets the person's `unavailable` presence, the server leaves their rooms, presence stops, and their new messages in its portals get `failed` ("X no longer lets Y act for them").
- A gateway can't tell who is there (M7). For a person without a grant, below `open` reach, or missing, it gets the same `service-unavailable` with no text, also for privileged stanzas.
- LOWs: iq results reach a person's app only for iqs it asked; a stranger's `subscribe` is accepted only if their contact rules let them in; the component port is loopback-only by default, with a LAN address an opt-in (`HOMEWREN_XMPP_COMPONENT_LAN=on`); link stripping is case-insensitive.

**§6.11 for bridges, components and bots.** The owner's rule, applied through `store.ExternalRelayAllowed`:
- A bridge's requests about a conversation without a local owner, or hosted elsewhere, are `not_found`, and its feed leaves such conversations out. A component relays nothing either way. A portal from an invitation is checked when it is made.
- A bot that declares `reaches` is an external link. It joins and acts only in conversations hosted here that a household person owns (unheld). A bot without `reaches` is a household agent, unaffected.

**Bots.**
- `UpdateBot` and adding a bot both lock the bot's row (M11), so a bot can't end up `reads: "all"` in a group.
- A bot's token is never a person's, even while the bot is being deleted.
- A private answer or an ack reaches the person who asked only while they are still in the conversation and not held there.
- Signing in as a bot, a bridged user or a bridge spends the same password check as a wrong password for a person, so timing doesn't tell which usernames exist.

**Found on the way.** `PUT /me/bridges/{id}` shared one variable across requests, so after any `act_as: false` every later grant was a revocation. Fixed.

## 2026-12-14: security review fixes, part 1: federation, reach and requests (review, owner)
A security review reproduced several ways for other servers to get around "a secure channel, not a wiretap". This part fixes the federation, reach and request findings. The bridges, components, third-party and bots findings are in part 2. Spec §6.10, new §6.11, §10.6, §12.4, §12.5, §12.8, §14.3 and §14.10. Tests: `TestSEC1…` in `internal/api/security_test.go` and `internal/xmpp/security_test.go`.

**The owner's rule (new §6.11): external links serve the household.**
- In the owner's words: "ANY external links can ONLY be used by (a) someone on the local server (b) A group chat that is owned by someone on the local server".
- A conversation with an external party (someone on another server or network, or a bridged person) must be hosted here and be either a direct chat with a household person or a group a household person owns.
- The core check is `store.ExternalRelayAllowed`. Every create and add path calls it, and the bridges and components code calls it too.
- **Ownership (decided here, the simplest safe choice).** There is no ownership transfer, so ownership changes only when owners leave.
  - The last household owner can't leave a group with external members (`forbidden`). They lock it or remove those members first.
  - When lowered reach makes that owner leave, the external members are removed with them.
  - An owner whose own membership is a pending request (an invitation portal) still counts as an owner.

**Replicas (C1, critical).**
- A replica must have a member on the host's own server. A direct replica is exactly one of ours plus one of the host's.
- Starting a direct chat never reuses a replica that holds the pair's key but whose host isn't the other person's server. That replica gives up the key.
- Feed messages from senders the host can't speak for are dropped:
  - one of our people, unless we forwarded that very message (the message id is noted after the host accepts the forward);
  - in a direct chat, anyone not on the host's server;
  - in a group, anyone on a third server who isn't a member.
- **Deviation from the review's wording.** A current member on a third server may still send in a group. Otherwise groups spanning three servers would break (spec §12.4). Trusting the host for its own group's membership is inherent to one-host-per-conversation.

**Bridged people, bots and bridge users (H1).**
- To other servers and XMPP they are accounts that don't exist: `/fed/users`, decide, vCard, ping, presence and messages all treat them that way.
- A replica never holds them, because the feed resolves this server's addresses to people only.

**Reach and requests.**
- **H2:** accepting or un-holding a request checks reach again, and lowering reach refuses pending requests that are now out of reach.
- **H3:** a replica seen for the first time checks each local member's reach against every member, and the contact rules against the event's `by`. A `by` naming one of ours counts only if that person is an unheld member here.
- **H4:** a remote adder gets the same 404 for a refused, out-of-reach, disabled, bridged or bot account as for a missing one, with nothing written.
  - A stranger's add of a household person is a held membership with only a private `request.new`. Accepting reveals it with `member.added`.
  - Held members are left out of member lists, snapshots, MUC occupants, typing, ephemeral messages and call counts (M2).

**The rest.**
- **M3:** the XMPP roster lists only household people under "Household". Others appear without a group: bridged direct partners, accepted contacts and disabled past partners. Held strangers and bots never appear.
- **M4:** the 20-message cap applies to replicas (later messages aren't stored) and to sends into a conversation hosted here that only holds full requests (`forbidden`).
- **Lows:**
  - `/fed/users` refuses an `as` with a scheme and answers no faster than 25 ms.
  - A bridge can't use `GET /lookup`, itself or acting as someone.

**Left open.**
- A host can still fake reactions and read markers attributed to our people in its own conversations. Matching them like messages would need a forwarded-action log.
- An XMPP server-level ping or disco still creates the stranger's remote row, as before. It no longer changes any reach decision.

## 2026-12-14: XMPP components (XEP-0114) are bridges (Phase 5)
Homewren now accepts XMPP gateways (Slidge: slidgram, slidgnal, matteridge) on a component port, and treats each as a bridge (§10). Spec §14.13 and the `transport` field in §10.1. Storage: `migrations/0013_components.sql`; tests XC1–XC12.
- **A component is registered as a bridge, not configured.** `POST /admin/bridges` with `"transport": "xmpp-component"` and a `domain` (a subdomain of the XMPP domain). It gets a range, reaches, features, a lock and per-person consent like an HTTP bridge, and its contacts are bridged users, never `xmpp:` contacts. So a Telegram gateway is red and a Signal one amber ("encrypted to the home server"), whatever protocol it speaks.
- **Off by default, loopback or LAN only.** XEP-0114 is plaintext. `HOMEWREN_XMPP_COMPONENT_LISTEN` must name the loopback or a private address unless `HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS=on`, and peers must be local too. The log warns when it isn't the loopback.
- **The secret can't be stored as a plain hash.** XEP-0114's digest is SHA-1(stream id + secret), so the server must be able to compute it. Each secret is an HMAC of the bridge id and a random nonce under a key file in `HOMEWREN_DATA_DIR` (`component.key`, 0600); the database holds the nonce and SHA-256(secret). A database dump alone doesn't let anyone connect; the key file and the database together do, which is no worse than the server itself. The digest is compared in constant time, and failures are rate-limited per address.
- **Consent before anything.** A person's grant (`PUT /me/bridges/{id}`) is required before the gateway can reach them, act for them (XEP-0356), or be used from their XMPP app, including registering with it. Homewren never registers people with a gateway on its own. Discovery is allowed so apps can show the gateway.
- **The server is the member's MUC client** for gateway rooms (resource `homewren-gateway`), and portals are per person: a group on Telegram that two household members are both in becomes two group portals, one each, because each mirrors that person's account. XMPP apps see the HFCP group, not the gateway's room.
- **Outbound only from the portal's person.** Another household member added to a portal can't write through someone else's Telegram account; their messages get `msg.status failed`.
- **Rate limits are backpressure.** The bridge's bucket (`HOMEWREN_BRIDGE_BURST`, `HOMEWREN_BRIDGE_RATE`) slows reading the component's stream rather than dropping stanzas.
- **Refused links are removed.** A gateway configured to pass the network's own file URLs would send apps to a refused host; such links become a note. Gateways should upload to this server (XEP-0363).
- **The roster no longer lists every bridged user.** Bridged users appear in an XMPP app's roster only when they share a direct conversation with that person. This applies to HTTP bridges too; before, every bridged contact of every bridge filled everyone's roster.
- **Slidcord (Discord) is refused:** it is a self-bot, against Discord's terms, and puts the person's account at risk.
- **Not done:** HFCP-app-only people can't register with a gateway yet (they need an XMPP app once; a later version could mirror the gateway's chat into a conversation with `<prefix>bridge`); typing from HFCP apps isn't sent to gateways; delivery is untested against a real Slidge, including whether its disco#items lists a person's groups.

## 2026-12-14: the Matrix gateway against the real Homewren, and its §10 changes (Phase 7)
The Matrix gateway (`homewren-bridges/matrix`) now runs end to end against a real Homewren (and a real Tuwunel; see its README). Its proposed §10 changes, decided here and made in §10 (the event list in §8 gains `bridge.request`). Storage: `migrations/0011_bridge_remote.sql`; tests B15–B18.
- **`GET /bridge` names the bridge's `device`.** §10.2 tells a bridge to recognise its echoes by `from.device`, but nothing told it its device. (The gateway's proposed `GET /bridge/me` is this.)
- **A `sent` status may carry `remote_id`**, kept per bridge (two bridges can share a conversation) in `message_remotes`, so `GET /bridge/messages?remote_id=` finds household messages too and a bridge needs no table of its own for that direction. Set once; anything else is `conflict.txn`.
- **Moderation deletes:** a bridge as itself (no `HFCP-Act-As`) may delete a bridged user's message in its own portal, because the remote network removed it. It could already write as those users, so this grants nothing new; household members' messages are never deleted this way.
- **Invitations follow contact rules, reusing held memberships.** `invited_by` on `POST /bridge/conversations` names the remote person whose invitation the portal answers. The owner's rules for the bridge's `net` decide: let in, held as a request (`members.hold = 'request'`, the same Requests inbox and events as §6.10), or `reach.denied`. So `strangers: requests` is now allowed for bridged networks (it was refused as unsupported). The bridge learns the answer from `bridge.request`. A decline stays silent to the remote side: the bridge leaves the invitation unanswered.
- **`reaches` for federated bridges** lists the servers the bridge itself connects to (the household's homeserver), not every server in a room; rooms name theirs in `servers`.
- **Not done:** typing for bridges (typing is WebSocket-only and ephemeral; the long-poll feed a bridge follows doesn't carry it, so this needs ephemeral events in the bridge's feed first); turning an existing group into a portal (needs a decision on whose remote account hosts the room and a gateway flow to create it); not storing `/login` arguments (interactions are §11's, and the gateway links accounts with an admin command, so passwords never pass through Homewren).

## 2026-12-14: the Bots profile on the server, a household bot, and bridge tooling (Phase 4)
Spec §11 as written, with these decisions, made in §11 itself (and the §4 discovery example). Storage: `migrations/0012_bots.sql`; tests BOT1–BOT9.
- **Approval is for refused hosts only.** Anyone may make a bot (if `bots.create` allows); an admin approves only a bot that says it reaches a refused host (`allow_refused`). A bot that later comes to reach one without approval, or loses its approval, **leaves every conversation** and the answer lists them in `left` (the same shape as lowering an account's reach). Refusing the change instead would teach owners to leave hosts out of `reaches`; leaving keeps the statement honest and the conversations clean.
- **What a `mentions` bot receives is decided when a message is sent** (`messages.to_bots`: it mentions the bot, or replies to one of its messages). So later edits and deletes reach it, as §11.2 says, and an edit that adds a mention doesn't retroactively send the message (it would arrive as an edit of something the bot never got). Ephemeral messages reach it only when they mention it. A `mentions` bot in a group gets no read markers, other people's reactions or delivery reports; conversation, membership and `commands.updated` events, yes. The feed uses its own predicate (`visibleEventBot`), so people's feed query is unchanged.
- **Bots see history as `joined`**, like bridged users, and `last_message`, search, reactions and file access use the same filter.
- **Bots are owners of their direct conversations** (both members of a direct conversation are), so a bot could have deleted people's messages; it now deletes only its own.
- **A bot's token can't**: sign in or out, change account settings, use push, admin, calls, `/users`, `/lookup`, requests, make or manage bots, add members, change conversations, invoke commands or press buttons. It can set its own commands and webhooks. Its direct chats: its owner, or someone it currently shares a conversation with, never another bot.
- **Interactions are stored, briefly.** They must be, to answer within 15 minutes and to make invocations idempotent (`(device, txn)`, like sends). `interaction.new` stores only the id and is filled in when served, like message events; rows are purged after a day (their options hold what people typed), after which the event is `{id, conv, expired: true}`. A late or foreign answer is `not_found`.
- **Answers are idempotent by default:** `respond` takes an optional `txn`; without one the server uses the interaction's id, so a retry returns the original and a deliberate second answer needs its own `txn`. Webhook posts take an optional `txn` too.
- **The lock:** a bot that reaches nothing is listed as a party at level `local` (it shows on the lock sheet without changing the lock); otherwise its hosts are classified exactly like a bridge's (refused or decrypting red, passthrough amber, unlisted yellow). Conversations carry `bots: [{addr, name, owner, reads, reaches}]`. Bots don't change `tier` or narrow `features`. The classification is duplicated from `Bridge.parties` rather than shared, to keep this change out of `bridges.go` while the Matrix work edits it; merging them is a small follow-up.
- **Finding bots:** `GET /users` lists public bots and your own, never other people's private bots (before, it listed every account that wasn't bridged).
- **Rate limit:** 5 messages, then 1 a second, per bot and conversation, counting sends, answers and webhook posts.
- **Limits chosen:** 25 bots per person, 100 webhooks per bot, `text` options up to 2,000 characters, at most 25 choices per option.
- **Schemas:** `interaction` gains `expired` and the answer's `txn`; `conversation` gains `bots`; a bot's `reaches` entries carry `level` (the server already sent it).

## 2026-12-14: chat marks for other networks (owner)
From the twelve mockups (https://claude.ai/artifact/CgLa6mQr3spj2hbFE9nTjn) the owner chose ideas 2, 6, 9 and 12, used together. Spec §6.2 describes them for the reference apps.
- **Toned-down bubble (2).** In any conversation whose lock isn't light or dark green (`platform`, `middleman`, `compromised`), your own bubbles take a low-chroma step of the accent. This replaces the earlier "bubbles are never recoloured". The trigger is the lock level, not just "external".
- **Three bubble tones (owner, later that night).** "3 levels of tint / colour for the bubbles: standard, slightly discoloured for something like an old server or feature loss but still secure, and a much more discoloured one for potential security risk." So: the full accent; *reduced* (still `local`/`secure`, but `features` lacks something your server offers); *muted* (any other lock level, which outranks lost features). Web tokens `--c-accent-reduced` (#3c62b4 light, #375dae dark); Android `bubbleOutReduced` (#3D757B light, #5AA8AF dark).
- **Avatar badge (6).** A neutral network glyph on each external person's avatar, never on yours. A group avatar counts them.
- **Subtitle (9).** "on XMPP · frank@jabber.org"; list previews start with the network; the separate header chip goes.
- **Send-button badge (12).** The same glyph on the send button, with the accessible name "Send over XMPP". The "Message on XMPP" placeholder (idea 10) was not chosen.

## 2026-12-14: one company, but end-to-end encrypted, is amber (owner)
The owner: "for one company run stuff its allowed if its e2ee but with the orange warning which now means more of 'someone can see metadata but not messages' and if it isnt then its red".
- Amber (`middleman`) now reads as "someone can see metadata, but not messages", for tunnels and for these platforms alike.
- List `2026-12-14.6` adds the refuse category `platforms-e2ee` at level `middleman`: `signal.org`, `wire.com`, `threema.ch`, `threema.com`. Homewren still never contacts them; only a bridge does, and its conversations are amber. A Threema bridge must use E2E mode, not the hosted "Basic" gateway, which encrypts on Threema's side.
- Everything else in `platforms` stays red: big tech (WhatsApp, Messenger, Instagram) and chats the company can read (Telegram cloud chats, Discord, Slack, Bluesky DMs). WhatsApp is end-to-end encrypted but run by Meta, so it stays red under the big-tech rule; that is flagged to the owner.
- `bridges.go`: a refused host takes its entry's level, and a red one beats an amber one (TestB14).

## 2026-12-14: chat services run by one company are refused like big tech
The federation research found a hole: a bridge to a centralised chat service that isn't big tech showed yellow, though one company sees (and for Threema Basic or Bluesky, reads) every message. That contradicts the owner's rule that one company seeing who you message is worse than plaintext at home.
- List `2026-12-14.5`: `platforms` now covers messaging platforms run by one company, big tech or not, and adds `bsky.chat` (Bluesky's DM service), `threema.ch`, `threema.com` and `wire.com`. `bigtech` adds Meta's `threads.net` and `threads.com`, for a future ActivityPub gateway.
- So bridges to them are red, and Homewren never contacts them. Self-hosted team chat (Zulip, Mattermost) and federated networks are untouched. Germ's hosts weren't identified; add them when known.

## 2026-12-14: reach, contact rules, requests and choosing the protocol (owner)
The owner asked for three things: pick the protocol when one domain runs several; a per-person allowlist, per protocol, that holds even under open federation; and an admin-set reach per account (`local`, `verified`, `open`) that limits both directions. Spec §3.2, §6.1, §6.2, §6.8, new §6.10, §7–§9, §12.4, §12.8, §14.3 and §14.10; `migrations/0010_reach.sql`; tests RE1–RE7 and RQ1–RQ4.
- **The same address on two networks is two people.** An XMPP contact's key is network-qualified, `xmpp:bob@example.com` (RFC 5122), and HFCP people keep the plain form, so `users.localpart` stays unique. `hfcp:` on input means HFCP only. A plain address keeps the old rule (HFCP first, XMPP only when the domain clearly runs no HFCP server). The migration rewrites existing XMPP rows and the `addr`/`by` of their stored events. Apps show the address without the scheme, next to a network chip.
- **`GET /v1/lookup?addr=`** lists the options (HFCP first, preferred; then XMPP), each with `available`, `trust`, `level` and, when it can't be used, `why` and a `code`. It asks the other HFCP server `GET /fed/users/{u}?as=<asker>`, so that server's rules decide the answer, and probes XMPP with the same connection first contact uses. Rate-limited per account (20, then one every 3 s). A paired domain is HFCP only.
- **Reach** limits both directions: outbound actions get `reach.denied`, inbound contact from outside it looks exactly like a nonexistent account (`/fed/users` 404, XMPP `service-unavailable`, presence dropped). Accounts below `open` send nothing over server-to-server XMPP and can't grant bridges or be in portals.
- **Contact rules** per person and network: list (address or exact domain), `contacts`, `paired` (HFCP), then `strangers` = `requests` | `refuse` | `allow` (bridge nets only). Household members are never subject to them.
- **Requests are held memberships** (`members.hold` = `request` | `declined` | `refused`). A held membership is not a membership to the API: no events, pushes, unread, calls or list entry, and reads and writes are `not_found` (the design said `forbidden` for writes and allowed reads; `not_found` reuses the one membership check and leaks less). The preview comes from `GET /requests`. Accepting writes a private `conv.created` (an event with both `conv` and `user`, visible to that user only) and `request.removed`. Caps: 20 held messages per request, 50 pending requests per person.
- **Leaks fixed on the way:** an XMPP message to a nonexistent account got `item-not-found` while a blocked sender got `service-unavailable` (an existence oracle); subscriptions were auto-approved and probes answered for anyone; ping and vCard answered for any existing account. All now depend on the contact rules. A user's own XMPP app's outgoing traffic (rooms elsewhere, queries) is remembered for a day so the answers still come back.
- **Bridges** (built alongside, not changed here): bridged users count as `open`-reach parties; `PUT /me/bridges/{id}` and portals are checked by wrappers in `internal/api/reach.go`; bridge nets accept only `allow` or `refuse` for strangers until portals can be held.
- **Owner decisions taken as defaults** (open for the owner to change):
  - D1. New accounts default to `open` reach (alternative: `verified`).
  - D2. Lowering a reach makes the account leave the conflicting conversations (alternatives: refuse until resolved, or remove the remote people).
  - D3. Children: out of reach is refused, no guardian approval queue. **Superseded 2026-12-25** (children's accounts, above).
  - D4. No push for a new request (a quiet "New message request" push is possible).
  - D5. Bridge networks let strangers in by default (`allow`): the person linked that account.
  - D6. The spec artifact is regenerated locally; republishing is left to the coordinator.
  - D7. Out of scope: first-contact content limits, per-domain rate budgets, report-and-block (XEP-0377), a lockdown switch.
  - D8. An XMPP app can't choose: with both identities known, it reaches the HFCP one.

## 2026-12-14: whatever decrypts is red; passthrough tunnels stay amber (owner)
- The owner's words: "anything that decrypts is a red but any managed tunnel that preserves encryption is an amber". Decrypting providers stay **allowed** (action `warn`, the operator's choice). The lock is red, and the explanation says plainly that the provider can read every message.
- `spec/third-party-hosts.json` (version `2026-12-14.4`) gives every category a `level`:
  - **Amber (`middleman`):** `relay` (Tailscale and Funnel, ZeroTier, NetBird, ngrok TCP `tcp.*.ngrok.io`, bore) and `cloud` (machines and storage: AWS, Azure, DigitalOcean).
  - **Red (`compromised`), allowed:** `relay-decrypting` (Cloudflare Tunnel, ngrok HTTP, localtunnel, Serveo, Pinggy), `cloud-decrypting` (Cloudflare's proxy, CloudFront, Akamai, Fastly, Azure Front Door, AWS load balancers) and `hosting` (GitHub Pages, Vercel, Netlify, Fly.io: their edges terminate TLS, and for a web client they serve the code; this goes beyond the owner's words and is open below).
  - A warned category without a level counts as red (fail closed).
- **Detection, server side.** Proxies detected from request headers (`Cf-Ray`…) are reported in discovery as `about: proxy`, category `cloud-decrypting`, level `compromised`, with `detected` naming the headers. Every discovery warning carries its `level`. Clients take the worse of that and their own list's level.
- **Detection, the app's own check.** New `GET /v1/tls-binding` returns a statement signed with the server's Ed25519 identity key (the federation key, now made even when federation is off). It says where this connection's TLS ended (`server`, `proxy` or `none`), with the connection's RFC 9266 channel binding when Homewren terminated TLS itself, and the SPKI pins of its certificate. `HOMEWREN_TLS_PROXY_CERT` adds the household's own Caddy certificate.
  - Android 10+ compares bindings on the same socket. A mismatch, or a statement not signed by the pinned key, is red.
  - The key is pinned on first use, so the check can raise the lock but never lower it. Lowering needs a verified key (QR pairing, not built yet).
  - Browsers can't see bindings or certificates, so the web app relies on the list and the headers.
- **Inner encryption layer.** Researched and designed, not implemented: Noise NK over one WebSocket, the key pinned by QR code, files via one-time sealed tickets, amber "Through Cloudflare · messages sealed" only with a verified key. It is in the spec's draft appendix and the prototype `internal/sealed` (not wired in). Research page: https://claude.ai/artifact/N39QW4jhhpTzewf4ghmJFZ (private until shared).
- **Open for the owner:**
  - Is app hosting red, or amber for a web client only?
  - Should unsealed sign-in be refused through a detected proxy?
  - Should sign-in pause when the phone's TLS check fails first?
  - QR pairing screens.
  - What happens to a reinstalled server's new key?
  - Which X25519 implementation for Android 8–12?
  - Should padding be a setting?

## 2026-12-14: the Bridges profile on the server, and a Discord bridge (Phase 7, first network)
The server side of spec §10 as written, with these clarifications made in the spec (the Matrix bridge builds against them):
- **Bridges declare `features`.** A bridge carries only some of the core features across (Discord has no read receipts). The admin sets `features` at registration, and the bridge can declare them itself (`PATCH /bridge`). Its conversations' features are narrowed to them; `search` is kept, since it runs at home. Default: edit, delete, reactions, replies, read, files. Before, §2.1 said "bridges map their own" with no way to say what.
- **`GET /bridge`** returns the bridge's own object, so a bridge learns its prefix, net and own user from its token alone.
- **The feed covers portals from their creation**, not only conversations with a range member: otherwise a fresh portal (owner only) is invisible to the bridge until the first remote person joins, and the owner's first message is lost. Portals also carry `bridges` (and so the lock) from creation.
- **Acting as a person is limited to the portal endpoints** (send, read, members, rename, edit, delete, react, upload) in the bridge's own portals; a bridge can't use `/users`, the denied list, or change `federation`, `federation_peers` or `history`, with or without the header. A bridge only ever puts its own users and people who allowed it into conversations.
- **`reply_to` from a bridge** is checked against what the bridge can read, not what the acting bridged user can: a Discord person who joins later still replies to what they saw relayed. Household history from before a bridged user joined stays out of reach (B7).
- **Exact responses** for the `/bridge` endpoints (`201`/`200`, `{messages}` from import, `204` for status and grants, `GET /me/bridges` items), a retried import batch returning the originals, `remote_id` reuse as `conflict.txn`, `origin` only from bridges.
- **Deleted bridges stay listed** (`deleted: true`) and keep their prefix, so a new bridge can't inherit old addresses. Usernames inside any bridge prefix are refused at registration.
- **Federated bridges** name each remote server as its own party (`kind: "network"`); a federated bridge that itself reaches a refused host is also `compromised`.
- **A bridge's warned hosts set the lock by their level** (list `2026-12-14.4`): a host that decrypts (Cloudflare Tunnel, ngrok HTTP, hosting) makes it red, one that passes encryption through (Tailscale, TCP tunnels) amber, and a warned host without a level red (fail closed). `reaches` entries carry `level`. Remote servers of a federated bridge follow the same rule, except that a refused but not big-tech server (matrix.org) stays `platform`, as §10.7 says.
- **Rate limits:** 300-request bursts, then 50 a second per bridge (`HOMEWREN_BRIDGE_BURST`, `HOMEWREN_BRIDGE_RATE`); every `rate_limited` now carries `retry_after` and `Retry-After`.
- **`reaches`** may list names without a dot and addresses (a homeserver on the LAN). `HFCP-Act-As` is in the CORS allow list.
- Storage: `migrations/0008_bridges.sql` (`bridges`, `bridge_grants`, `users.kind/bridge_id/remote_id/remote`, portal columns on `conversations`, a unique `(conv_id, origin.remote_id)` index).

**Discord bridge** (`homewren-bridges/discord`, AGPL): a Discord *bot* (self-bots break Discord's terms), hand-written Gateway v10 and REST clients on the standard library and coder/websocket, a JSON mapping file instead of a database. Each linked channel is a group portal owned by one person; HFCP messages go out through a channel webhook under the sender's name with no pings; Discord people come in as `Name (Discord)`. It declares edit, delete, reactions, replies and files. Linking always makes a new conversation, so nothing said at home before the link reaches Discord. Discord is on the refused list, so every portal shows the red lock naming it.

## 2026-12-14: federation between HFCP servers (Phase 2)
- **Two tiers.** `HOMEWREN_FEDERATION=off|closed|open|both` (default `off`). Closed = paired servers only: admins exchange a one-time invite and compare a six-digit code, so the whole channel is verified (green lock). Open = any HFCP server that allows it, known by its domain: its key is published in `https://<domain>/.well-known/hfcp` over WebPKI TLS and cached for an hour. Open peers are "Unverified server" (yellow). Pairing an open peer later upgrades it in place (same peer row, users and cursor; `trust` flips to `paired`).
- **The comparison code includes a nonce** (review fix). Without one, anyone who intercepted an invite (secret plus A's key, with B's key public in discovery) could grind about 2^20 keys of their own until the six digits matched, then impersonate B to A. A now picks 16 random bytes after receiving B's key and returns them in its signed answer, so a key must be committed before the nonce is known.
- **Peer changes reach apps live.** Pairing an open peer, or a peer reporting a new version or features, rewrites the lock and features of every current conversation with its people and emits `conv.updated` (`store.retierDomain`: conversation rows locked in id order, then the change, then `event_seq`). Before, apps kept the old yellow lock until they reloaded.
- **A peer shows as synced once a signed `/fed/info` exchange works**, not only when the first long poll returns (which can take the whole poll timeout on a quiet server), so a fresh pairing doesn't read "Not synced yet" for half a minute.
- **Open-tier peers stay off private addresses** (review fix). An open peer is anyone with a domain; its DNS could point Homewren at the household LAN (router admin pages, other services). The dialer checks the resolved address and refuses loopback, private, link-local, CGNAT and NAT64 ranges unless the host belongs to a paired peer (whose URL may legitimately be a LAN or VPN address).
- **Identity key: Ed25519**, one per server, in `server_meta` (`fed_key`). Discovery publishes it with a fingerprint (first 16 bytes of SHA-256).
- **Signatures over TLS, not mutual TLS.** TLS usually ends at Caddy, where a client certificate never reaches Homewren. Every request and every response is signed (method, path, both domains, time, body hash; the response signature binds the request's). Clock skew ±5 min. No redirects between servers. Server-to-server traffic must be TLS even when the client side runs in test mode.
- **The domain is identity, not routing.** A peer's URL may be a VPN or LAN address; `HOMEWREN_FED_CA` adds a root for private certificates; `HOMEWREN_FED_VERIFY_DOMAIN` optionally checks the domain's published key at pairing. Peers on refused hosts are refused; warned hosts are allowed and reported in discovery `warnings` with `about: "peer"`.
- **Remote people are rows in `users`** with `domain`, `network` (`hfcp`/`xmpp`) and `trust` (`paired`/`open`) set and the full address (`alice@a.example`) in `localpart` (no clash: `@` isn't a valid localpart character). They can't sign in (no password, disabled) and aren't listed in `GET /users`. Each has a revoked "federation" device so messages keep a valid `device_id`. So members, senders, reactions and read markers need no special cases. `store.UpsertRemoteUser` is the shared entry point (the XMPP server-to-server work reuses it).
- **One host, replicas elsewhere, one code path.** The creating server hosts a conversation and numbers it. Other servers keep replicas (`host` = the host's domain) with the host's ids and `n`, and write their own local events. Replicas change only by applying the host's feed (`GET /fed/events`, long-poll, per-event transaction that also moves the saved cursor, so a restart resumes exactly). Forwarded writes wait until the cursor reaches the host's `seq` before answering the app, so apps see the usual synchronous API.
- **No durable outbound queue.** A forwarded write retries three times quickly, then fails with `federation.unavailable` (503); the app's own retry is safe because sends carry a `txn` derived from (device, txn) and other writes carry a random `id` the host remembers for 7 days (`fed_writes`). A queue would mean answering apps with messages that have no `n` yet, which the core never does. Revisit if offline peers turn out to be common.
- **Files**: uploaded to the host before the send (`POST /fed/media`), fetched by replicas (`GET /fed/media/{id}`, hash-checked) and served locally, so apps only ever download from their own server.
- **`federation_peers: paired|any`** per conversation (default `paired`): open-tier servers and other networks join only conversations whose owner chose `any`; otherwise `federation.peer_not_allowed`. Direct conversations with an open-tier person start as `any`.
- **Five lock levels**, computed by the server per conversation as `security: {level, parties}`: `local` (dark green, home mark), `secure` (green, closed lock: paired HFCP servers only), `platform` (yellow, globe/link lock: another network, an open-tier server, a non-big-tech bridge), `middleman` (amber, warning lock: a warned host on the path, or a third-party proxy seen in front of a peer), `compromised` (red, open lock). Worst wins. The account-level lock keeps three (`secure`/`middleman`/`compromised`). Bridges and bots map onto the same levels (§10.7, §11.8).
- **Features as a lowest common denominator.** Discovery carries the protocol `version` and `features`; peers advertise what they carry across servers at `GET /fed/info` (stored per peer, refreshed every 6 hours by the pull loop). A conversation's `features` = this server's ∩ each HFCP server's ∩ each network's mapping (XMPP: edit, reactions, replies, read, files); `search` is per server and not narrowed. `tier` stays `hfcp` for any natively federating HFCP server, older ones included; `external` means someone is reached through another network.
- **Not in v0.1:** calls, typing and ephemeral messages across servers, shared-history backfill for remote joiners, remote avatars, key rotation, moving a conversation's host.

## 2026-12-14: XMPP server to server (Phase 3, part 2)
- **On with open federation only.** XMPP servers are known by their domain, like open-tier HFCP servers, so `HOMEWREN_XMPP=on` plus `HOMEWREN_FEDERATION=open|both` turns on ports 5269 (STARTTLS required) and 5270 (direct TLS, XEP-0368). `closed` keeps XMPP to the household's own apps.
- **Authentication: certificates first, dialback inside TLS.** SASL EXTERNAL when the peer's certificate is valid for its domain under WebPKI (no client-auth EKU required: public CAs stopped issuing it), else XEP-0220 dialback. Dialback never runs on a plaintext stream, and the authoritative server we ask must present a valid certificate (XEP-0344). The dialback key is HMAC-SHA256 over the domains and stream id with a per-process secret (a restart only fails in-flight verifications).
- **The same guards as HFCP open federation.** Every peer domain and SRV target goes through `thirdparty.Check`; dials go through `thirdparty.DialContext` and refuse non-public resolved addresses (checked in the dialer's `Control`, after DNS). `HOMEWREN_FED_CA` adds roots for both kinds of peer.
- **Contacts are remote people** (`store.UpsertRemoteUser`, `network: "xmpp"`, `trust: "open"`), so a chat with one is an ordinary direct conversation (`on`, `federation_peers: any`) that the federation layer marks `external`/`platform`. XMPP never downgrades a person already known over HFCP federation.
- **A remote session per contact.** Each XMPP contact gets a server-side session (subscribed to the hub under their federation device) that turns their events into stanzas for their server, and applies what their server sends through the same code as a local XMPP session. So mapping, ids, corrections, reactions, retractions and rooms are the client code, unchanged. The delivery cursor is stored (`xmpp_remote_cursors`), and events are taken off the feed only once the peer's stream is up: a down server gets its messages when it returns, with no separate queue.
- **One stream each way** (no XEP-0288), one per (our domain, peer domain): `groups.<domain>` authenticates on its own, so its DNS and certificate must exist.
- **Rooms elsewhere are pass-through.** A local XMPP app can join a room on jabber.org; the server relays presence, messages and queries without storing them. Mirroring remote rooms as HFCP conversations would need a replica model for MUC; not now.
- **Push (XEP-0357) is now offered**, over server-to-server XMPP, to app servers that pass the third-party list (self-hosted Prosody `mod_unified_push`, or the "up" proxy run by the household). Notifications carry only a count; the app's `publish-options` secret is stored with the registration (`xmpp_push`, per device). Vendor relays (`p2.siacs.eu`, `up.conversations.im` and others) stay refused. Homewren acting as the UnifiedPush rewrite proxy itself is a follow-up.
- **HFCP first, XMPP only for domains without HFCP** (review). Starting a chat with an unknown address asks the domain for an HFCP server first. Only a clear "no HFCP here" (discovery 404/410, no `hfcp` document, or no federation key) hands the address to XMPP (`fed.Service.SetFallback` → `xmpp.Server.EnsureContact`). An HFCP server that is merely down returns the error, so its people are never silently moved to the weaker channel.
- **A paired server's domain never speaks over XMPP** (review fix). The XMPP agent kept known HFCP people on HFCP, but a new address at a paired domain could still arrive over an XMPP stream authenticated only by WebPKI or dialback, bypassing the pinned key and SAS. `xmpp.Server.remote` now refuses any address whose domain is a paired peer (test XS8).
- **vcard-temp** answers display names (read-only), so apps show names for contacts on other servers.
- **Blocking (XEP-0191) only for people and servers elsewhere** (`xmpp_blocks`): open federation lets strangers write, so each user can shut out a JID or a domain. Household members can't be blocked over XMPP; HFCP has no blocking between members.
- **Not yet:** XEP-0198 between servers (a stream that dies mid-write can lose what was written into it), XEP-0288, PEP, rate limits on first contact from strangers, and tests against Prosody or ejabberd (no network to pull images; the tests run two Homewren servers against each other).

## 2026-12-14: XMPP clients as a front door (Phase 3, part 1)
- **Hand-rolled on `encoding/xml`, not `mellium.im/xmpp`.** The server side of the protocol that clients need is small: stream headers, STARTTLS, SASL PLAIN, bind, and stream management with resumption. Owning it lets one session object outlive its TCP connection (resumption) and plug into the hub like a WebSocket. Mellium's server-side pieces (SASL server, stream management, MUC) would have needed as much glue as they saved. There is no new dependency, and `mellium.im/xmpp` stays approved for later (server-to-server, or a client in tests).
- **XMPP users are HFCP users.** Same password (SASL PLAIN over TLS, against the argon2id hash; no SCRAM, which would need stored SCRAM keys). Each resource is an HFCP device (`XMPP: <resource>`), so XMPP sessions show in "devices", can be revoked, and give `(device, txn)` idempotency to resent stanzas (`txn` = `xmpp:<origin-id>`). Someone on an XMPP app is an ordinary member, not "external".
- **Same core.** Every XMPP write calls the store functions the API uses, then wakes the hub; every XMPP session subscribes to the hub like a WebSocket and turns committed events into stanzas. So HFCP-app sends reach XMPP and vice versa, with nothing in between.
- **IDs:** our stanza-id is the HFCP message id; the id the XMPP sender chose is kept beside it (`xmpp_message_ids`, the XMPP part of `protocol_ids`) and used as the message's `id` attribute, so corrections and reactions from either side line up.
- **Groups are members-only, non-anonymous MUC rooms** at `<conversation id>@groups.<domain>`. Every member shows as an occupant, and nicknames are display names. Membership and settings change only in HFCP apps. Bookmarks come from private storage (XEP-0048/0049), derived from membership, so no PEP is needed.
- **No PEP, no OMEMO.** Not advertising PEP means Conversations, Gajim and Dino publish no OMEMO device lists and send plain messages. Encrypted payloads are refused with an explanation, never stored as text.
- **Roster = the household** (everyone on the server, plus past direct partners), derived rather than stored. Presence among XMPP sessions only.
- **Push (XEP-0357) not advertised.** Conversations' Play build uses `p2.siacs.eu` → FCM. That host, other vendor-relaying app servers and the hosted UnifiedPush rewrite proxy `up.conversations.im` are on the `push` refuse list (list `2026-12-14.3`, 261 hosts). F-Droid Conversations keeps its own connection, so stream management, CSI and ping are what matter.
- **Uploads** are XEP-0363 slots on the HTTPS API (`/v1/xmpp-upload/{slot}/{name}`), stored as ordinary HFCP files. Their links are long-lived capabilities, as on every XMPP server, unlike HFCP's expiring signed URLs. That is a documented trade-off.
- **Not yet:** server-to-server XMPP (next), PEP/avatars/vCards, blocking, receipts, outgoing chat markers. Status against XEP-0479 is in spec §14.12.

## 2026-12-14: an open bridge protocol and Discord-style bots (owner)
- The owner asked for a bridge protocol anyone can build on, and for bots so people can make their own automated users. Both are now full profiles in the spec: Bridges (§10) and Bots (§11).
- Shared shape: both use the ordinary client API and event feed, so any HFCP client library is most of a bridge or bot library. They connect in; the server never calls out to them (no outgoing webhooks), so nothing in the server contacts a third party on their behalf (§5.4).
- Bridges: an admin registers one with an address prefix (`wa.`). It acts as its users with `HFCP-Act-As`, and as a household member only after that person allows it (`PUT /me/bridges/{id}`). The server stores remote IDs for users, portals and messages, so bridges stay nearly stateless; a `txn` derived from the remote message ID makes retries safe. Backfill, delivery status, and setup through the bridge's own bot user with commands, so apps need no bridge-specific screens.
- Bots: anyone can make one if the admin allows. Like Discord: commands with typed options, buttons, private answers, and webhooks for scripts. By default a bot reads only mentions, replies and its interactions; reading everything is declared, shown and confirmed. Only conversation owners add bots to groups.
- Household protection: bridges and bots always see history as `joined`; apps warn before a bridged person joins a non-portal conversation.
- Lock per conversation: bridged conversations are at least yellow (`platform`; amber before the five lock levels). A centralised network reaching a refused host (WhatsApp → Meta) is red. A federated network (Matrix, XMPP) is yellow and names the remote servers, which keeps the earlier matrix.org decision. A bot that declares refused hosts (hosted AI) needs admin approval, and its conversations are red.
- Phase 4 now covers both profiles, a reference `loopback` bridge and a conformance suite in the bridges repo, and an example bot.

## 2026-12-14: Matrix through the owner's own Tuwunel, last (owner)
- The goal is that nobody uses a Matrix app. Every conversation goes through HFCP and its own apps: Linux, web and Android, with XMPP apps once XMPP lands. Matrix is only federation plumbing to people on other servers.
- Design: a separate gateway process, `hcp-matrix` (Go, mautrix-go appservice and crypto), between Homewren and the owner's existing Tuwunel. Homewren sees only plaintext and talks to it through the Bridges profile. The gateway is each household member's Matrix device: it decrypts and encrypts at the boundary. HFCP owns all local Matrix names (an exclusive appservice namespace). Tuwunel's client API stays localhost-only, with `trusted_servers = []`. Details: https://claude.ai/artifact/UvwkNwJYJepvrffURj2PFv (research: https://claude.ai/artifact/UGGavVqW1hnijsQmayQYMB).
- matrix.org contacts are allowed as a labelled boundary (yellow lock, “Another network”, naming matrix.org; amber before the owner's rule that another platform is yellow). Tuwunel federates with it; HFCP itself never contacts it, and matrix.org stays on the refused list.
- No existing bridges on the owner's Tuwunel to import.
- The gateway lives in the separate AGPL bridges repository, next to the WhatsApp bridge.
- Order: last, after XMPP and the other phases (roadmap Phase 7). XMPP OMEMO may come later; HFCP's core stays plaintext either way.

## 2026-12-14: a secure channel, not a wiretap (owner, non-negotiable)
- Inside the protocol (device and its own server; HFCP server and HFCP server) nothing contacts or routes through a third party, ever: no GMS/FCM, vendor push, public STUN/TURN, Tailscale relays, CDNs, analytics or telemetry. Spec §1 principle 10.
- Bridges (WhatsApp, Google Messages, lines through carriers) stay on the roadmap: talking to those networks is inherent, and they are treated as compromised. Certificates from a public CA are fine.
- Consequences: browser Web Push is removed (web clients notify while open); the Push profile sends only to the operator's own UnifiedPush distributor (`HOMEWREN_PUSH_HOSTS`, vendor hosts refused); calls use no ICE servers at all (then: livekit-android's Google STUN fallback was overridden; now the media server is Homewren itself); phone access docs use the LAN, self-hosted WireGuard or a domain, not Tailscale.
- The app is Kotlin Multiplatform (Android target now; iOS later if someone contributes) and must run on a de-Googled phone.
- Why, in the owner's words: one company seeing the metadata of who you message is worse than plaintext on a server physically in your home.
- Two tiers (spec §5.4, one shared list `spec/third-party-hosts.json`):
  - **Refuse**, as strictly as plaintext (`transport.third_party`, no setting to turn it off): vendor push, hosted messaging, big-tech platforms and services, public STUN/TURN and hosted media (LiveKit Cloud), telemetry, code CDNs, hosted AI.
  - **Warn**, allowed and shown to people: cloud hosting, tunnels (Cloudflare Tunnel or Zero Trust, Tailscale, ngrok), app hosting, and proxies or CDNs in front of the server. The owner calls cloud a "pre-swallowed poison pill": controllable, not bound by a messaging company's terms.
  - Admins may add entries in the database, never remove built-ins. Bridges are the bounded exception, each reaching only its own network.
- Calls route all media through the server's media server (an SFU); v0.1 uses no STUN or TURN at all, and clients pass an empty ICE list. A self-hosted TURN may come later.

## 2026-12-14: calls first, SSO deferred, load limits (owner and review)
- Phase 1 is calls (then a LiveKit sidecar; now in Homewren itself, see "calls in-process" above) and the Android app, texts and calls only, no SMS. Styled after the owner's Nilaya apps; tested on the owner's phone, never an emulator.
- SSO/OIDC is deferred; standard accounts only.
- Load testing (docs/10-PERFORMANCE.md) found that simultaneous logins could use 64 MiB each without limit. Password hashes are now capped at 2 at a time, freed memory is returned to the OS after a burst, WebSocket wakes are coalesced for 10 ms, and the database pool defaults to 16 connections.

## 2026-12-14: domains, federation and order of work (owner)
| Topic | Decision |
|---|---|
| Server domain | Optional. Without one, the server is fully local and usernames are bare. A bare username always means a user of this server. |
| What the domain is for | Identity for federation, verified at pairing. Traffic between servers can run over a VPN; the domain need not route to the server. |
| Federation | A per-conversation state: `off` (default, local only, bare addresses), `on` (owner opens it; needs a domain; every address in it gets the domain; no way back to `off`), `locked` (local only again, remote members removed, addresses keep the domain). |
| Conversation IDs | Never embed a domain (UUIDv7 is globally unique; the host is a separate field), so adding a domain changes no ID. |
| Changing the domain | Allowed only while no conversation has ever had federation on. |
| Order of work | Usable as a family app first: core, push, own Android app; then HFCP federation and XMPP; then WhatsApp bridge, lines, calls; Matrix last. |
| Web client | React + TypeScript + Tailwind, built with Vite (was: plain JS, no build). Look: "Discord meets iMessage". |
| Server and client are separate | Like a mail server and webmail: Homewren is API-only and never serves the client; web clients are hosted anywhere and connect to any server address. CORS on every endpoint (default any origin; bearer tokens, no cookies). |
| Client conveniences (from building the web client) | `txn` echoed on your own messages so pending sends match exactly; `GET /messages/{id}`; `member.added` carries the member; `registration` in discovery. |
| Encryption required | Homewren refuses unencrypted connections: TLS 1.3 at the server, or a trusted reverse proxy that terminated TLS and reports `https` (the proxy-to-server hop may be plain HTTP). Plain HTTP only with the `-insecure-plaintext-for-testing` command-line flag, which discovery announces. |
| History | Per-conversation setting: `joined` (default) or `shared`; owners change it, and it applies to the whole history at once. Events always start at join. |
| Spec artifact | **Superseded 2026-12-26 (above).** Was: the spec is published from `spec/PROTOCOL-v0.1.md` with `tools/spec_html.py`. |
| Calls | **Superseded 2026-12-14 (calls in-process, no LiveKit, above).** Was: LiveKit as a sidecar media server (SFU): Homewren signals calls and mints LiveKit access tokens with the stdlib (no LiveKit SDK), never relays media. Homewren learns who is connected by **polling** LiveKit's RoomService every 2 s while calls are live, plus clients' join/leave hints, instead of LiveKit webhooks, because Homewren refuses unencrypted inbound connections and webhooks would need an exception. One call per conversation (partial unique index). Ending a call writes an `hfcp.call` message through the normal message path. Acceptance test 37. |

## 2026-12-14: feasibility review

### Decided by the owner
| Topic | Decision | Was |
|---|---|---|
| Group size | Default cap 50, admin-configurable (lower is fine) | Soft cap 10 |
| Deleting | Purges the text and all revisions | Unspecified |
| Order of work | Server → PWA + push + WhatsApp bridge (family switches) → own Android app → XMPP → lines and calls → Matrix | XMPP first as the switch point |
| XMPP vs SMS | XMPP before SMS; SMS stretch goal removed from Phase 0 | SMS as Phase 0 stretch goal |
| Matrix | Full homeserver in Go, as planned, but last | Phase 3 |
| Testing during Phase 0 | Locally on the laptop; phone access (HTTPS) in Phase 0.5 | PWA install on Android in Phase 0 |
| Name | Keep "HCP" as a placeholder; rename before a public release (it collides with HashiCorp Cloud Platform). Renamed on 26 December 2026 (above) | Placeholder |
| Dev setup | Go in `~/.local/go`, Postgres 16 in Podman | Docker |
| Hosting | Same machine as Nilaya, own Postgres database; not a hard dependency | Unspecified |
| Phase 0 budget | 3–5 days, full scope minus SMS | 1 day |

### Decided in the review (correctness fixes)
| Problem | Fix |
|---|---|
| BIGSERIAL hands out `seq` at insert, so a client could skip an event that commits late | `event_seq` counter row; events commit in seq order (acceptance test 19) |
| `msg.new` stored the full message, so edited and deleted text stayed in the event log | Message events store the id only; filled with current state when served (test 20) |
| No starting point for a new device except replaying from 0 | `GET /v1/sync` snapshot (test 21) |
| Ephemeral messages with images left the image on disk | No files on ephemeral messages in v0.1; 24-hour GC of unreferenced files (tests 22, 23) |
| Deduplicated files had one owner, so a second uploader was locked out | `uploads (file, user)` table (test 23) |
| `<img>` can't send a bearer token | Signed media URLs added when serving (test 24) |
| `conflict.txn` couldn't be detected | `messages.txn_hash` |
| Rejoined members got duplicate events from the visibility join | `EXISTS` instead of a join |
| Unread counts undefined | Only other people's messages; sending advances your own `read_n` |
| Reaction keys capped at 16 bytes rejected family emoji | 64 bytes, one grapheme (test 26) |
| Changing `HOMEWREN_DOMAIN` would break every conversation ID | Superseded: conversation IDs no longer embed a domain, and the domain is fixed only once federation has been used (test 27) |
| Hindi search worry | Checked: `simple` tokenizes Devanagari correctly in UTF-8 and C locales. Added `pg_trgm` anyway for partial words and Hinglish (test 25) |

### Still open
- Whether mautrix bridgev2 network connectors can run behind an HFCP "Matrix side" (spike at the start of Phase 1).
- How phones reach the server: decided. LAN, self-hosted WireGuard or a domain with a reverse proxy; Tailscale or Cloudflare Tunnel also work, with a warning shown (spec §5.4).
- The real name.
