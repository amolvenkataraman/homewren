# Chat for Android

Homewren's Android app, for any HFCP server. On the phone it is called just "Chat"; its application ID and package are
`com.amolven.homewren`. Kotlin Multiplatform and Compose (Multiplatform), in the look of the Nilaya apps. No Google
services, no SMS, no push through Google: it is sideloaded and keeps its own connection to your server, and it talks
to nobody else (see "No third party" below). It runs on de-Googled phones (GrapheneOS, /e/OS, LineageOS without
gapps).

Texts and calls. Calls go through the server itself (Homewren is its own media server), with the plain WebRTC library
(`io.github.webrtc-sdk:android`, BSD-3, no dependencies) and nothing else in between.

## Build

Needs JDK 17 and the Android SDK (`local.properties` has `sdk.dir`). Gradle is set up for a one-core machine.

```
cd android
export JAVA_HOME=~/.gradle/jdks/temurin-17     # any JDK 17; this one was downloaded for this machine
nice -n 10 ./gradlew :core:testDebugUnitTest :app:testDebugUnitTest :app:assembleDebug
nice -n 10 ./gradlew :app:assembleRelease       # also runs ../tools/check-third-party.py and checkCallPath on the APK; fails on a finding
tools/check-no-google.sh                        # fails if a Google service or tracker gets in (and rechecks the APK)
nice -n 10 ./gradlew :app:lintDebug             # about a minute
HOMEWREN_SHOTS_DIR=/tmp/shots nice -n 10 ./gradlew :app:testDebugUnitTest --tests '*ScreenshotsTest*'   # renders screens as PNGs
```

The app needs Android 10 (API 29) or later: TLS 1.3 on every connection. The TLS exporter the lock's own check reads
(spec §5.4) is Android 12 (API 31) and later; on Android 10 and 11 that check stays "not checked".

The last line renders the screens on the computer, with no emulator or phone: Robolectric's native graphics draw the
real composables at a Pixel 7's size, in dark and light, and some at 360 and 480 dp wide; a second set renders the
cases that tend to differ on a real phone: a Samsung-sized screen with 3-button navigation (and Android's contrast
scrim, drawn as Android draws it), font scale 0.85, 1.15 and 1.3, 320 dp wide, the keyboard open, a busy account
(many chats, a 128 badge, long titles), test mode, and the sheets and dialogs in the windows they really open in.
Each overlay window (dialog, sheet, photo viewer) is laid out in the frame the window manager would give it, dimmed
as its flags ask, and its own system-bar colours and icons are drawn when it covers the screen. Renders go through the app's
own entry path, so they can't drift from the phone: the manifest's window theme, `showApp`/`showCall` in
`ui/Windows.kt` (edge to edge, the system bar icons; MainActivity and CallActivity use the same functions), `HomewrenApp`
for whole screens, the bundled font, and a phone's status and navigation bar insets, with the bars drawn in the
colours the window asked for. That covers sign-in, the chat list (full, empty, loading, offline), a chat (full and
empty), the lock's sheets, the amber sign-in dialog, the refusal screen, an incoming call, a video call (controls
shown and hidden), a voice call (also in a light-mode phone), the audio route picker, a group call, the "Call ended"
moment and the call bar over a chat; also the message actions, delete and emoji dialogs, the photo viewer, the
account, search and group info screens. Video frames are placeholders, since live video can't render on the JVM. All
renders run in one test: Compose's main dispatcher is made once per JVM, so a second Robolectric test would never run
its effects. Without `HOMEWREN_SHOTS_DIR` the normal test run skips these renders. The call UI is drawn by stateless
layouts (`IncomingLayout`, `OneToOneLayout`, `GroupCallLayout`, `CallEndedLayout`, `AudioRoutes`, `TileFrame` in
`calls/CallScreen.kt`; `CallBarLayout` in `ui/HomewrenApp.kt`), which the real screen fills from the call's media (`calls/CallMedia.kt`) and the renders
fill with demo data. `Chat.showForReview` shows a demo session without connecting; the app never calls it.

The font is Roboto 2.138 from AOSP (Apache-2.0), bundled in `ui/src/androidMain/res/font` (regular, medium, bold;
about 900 KB): text looks the same on every phone whatever its maker sets as the system font, and the same as in the
renders. Nothing downloads fonts.

The look follows the design spec (`SPEC.md` and the screens of the "HFCP mobile app design" canvas): its colour
tokens, type scale and radii are Nilaya's (`ui/NilayaTokens.kt`, `ui/NilayaTheme.kt`), its icons are vectors made from
the spec's SVGs (`ui/Icons.kt`; no icon library), and its components are in `ui/` (`NLockPill`, `NLockDot`,
`NSearchField`, `NFab`, `NSkeleton`, `NSwitch`, `NRadio`, `NCheckbox`, the full-pill `NButton` styles). The lock's
five levels each have their own colours, icon and words; `screens/LockUi.kt` draws them (the pill under a chat's name,
the sheets, the "Lock levels" page) while which level applies stays in core and `SecurityLock.kt`. The protocol picker
for an address on another domain (`screens/ProtocolPicker.kt`) is UI only: it asks `ChatHost.reachLookup`, null until
the server has a lookup API, and `PreviewReach` fakes its answers for the renders. Bridges are one per person (spec §10):
typing `net/…` in New chat (`matrix/bob:matrix.org`, `discord/<user or channel ID>`, `whatsapp/+number`) asks your own
bridge for that network, with hints for the networks you have; Settings › Bridges (`screens/BridgesUi.kt`) lists, adds
and manages them, and shows a new bridge's token once with the command that runs it. The rules (parsing, the lookup
row, errors, locks, path encoding) are in core's `api/Bridges.kt`, the same as the web's `lib/bridges.ts`, and
`PreviewBridges` fakes the server for the renders. Built-in bridges (§10.10, the server runs them: Matrix) get a card
at the top of Settings › Bridges (`screens/BuiltinBridgesUi.kt`): the Matrix ID, password (used once, never kept, the
field emptied as it is sent) and an optional recovery key, then the bridge's state in a sentence, Log in again, Log out
and Delete; no token. Admins turn each network off, on for everyone or on for chosen people, restart a paused worker and
set catching up in Settings › Bridges on this server (`app/ui/AdminBuiltin.kt`); the words are core's `api/Builtin.kt`.
Bridged people (`matrix/bob:example.org`) show presence when their bridge reports it, and nothing otherwise. Reduce motion (the system's "Remove
animations") stills the skeletons; the renders of the loading list use that, since an endless pulse never idles.
Chats with other networks carry the chosen chat marks, none with a hue of its own: your bubbles take a toned-down
teal (`bubbleOutMuted`) whenever the chat's lock is platform, middleman or compromised; a neutral network badge
(`NNetworkBadge`, glyphs drawn here, never a network's logo) sits on the avatar of each person on another network (a
count on a group's avatar) and on the send button ("Send over XMPP"); the line under the chat's name says "on XMPP ·
frank@jabber.org", and list previews start with "XMPP ·".

Dependencies come from Google's Maven and Maven Central only. Native libraries are built for arm64-v8a and
armeabi-v7a only (phones).

The APK is `app/build/outputs/apk/debug/app-debug.apk`. Install it on the phone over USB (developer options, USB
debugging) with

```
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

`-r` keeps the sign-in and cache across updates.

**With the old app (`com.amolven.hcp`) on the phone:** to Android this is another app. It installs next to the old
one, both are called "Chat", and nothing moves over: sign in again, and give it notifications, the microphone,
background use and full-screen calls again. The choice of background delivery, and texts that were still waiting to be
sent, stay in the old app. Chats are on the server, so they are all there after signing in. The old app uses the
protocol's old names, so it can't sign in to a server that speaks HFCP, and it gets no more updates: sign out in it,
uninstall it, and remove its entry from your devices if it is still listed. Pairing codes made before the rename
(`hcppair1:`) don't open in this app; make a new one.

Phone checks are in [TESTING_ON_PHONE.md](TESTING_ON_PHONE.md),
with four ways to reach a test server, self-hosted first: the same Wi-Fi (LAN test mode), your own WireGuard, a
public domain with a reverse proxy and a public-CA certificate, or Tailscale/Cloudflare Tunnel (works, but the
provider is in the path and the app shows a warning). Calls need the phone to reach the server's media ports directly (UDP
7882, or ICE over TCP 7881, at the addresses in `HOMEWREN_MEDIA_IPS`): there is no STUN or TURN.

Core tests against a real server: start Homewren in test mode on 127.0.0.1:8090 (see the top-level README) and run
`HOMEWREN_TEST_SERVER=http://127.0.0.1:8090 ./gradlew :core:testDebugUnitTest` (with `HOMEWREN_TEST_ADMIN=name:password` also
cards, a child's account and limits); without the variable the live test is
skipped.

## What it does

- **Sign in** to any HFCP server: address (a bare address means https; plain http only when typed, for a test
  server), username, password; create an account when the server's discovery says registration is open. A server in
  test mode (`"insecure": true`) gets a red warning that stays. The session token is sealed with an Android Keystore
  key; the phone shows up in your devices as its model name. When the server ends the session (signed out
  elsewhere, the device revoked, a 401), the app wipes what it kept and says so on the sign-in screen.
- **Chats:** avatars (or initials), the conversation's title or the other person, last message, time, unread
  count; search across messages; new direct or group chats from the server's people.
- **A conversation:** bubbles grouped by sender, day separators, "Seen" and "Seen by"; typing both ways; replies
  with a quote (tap it to jump), edits, deletes (asks first), reactions (six quick ones plus any emoji from the
  keyboard), copy; photos and files from the system photo picker or file picker, uploaded to `/media`, shown as
  thumbnails with a zoomable full-size viewer; disappearing messages (not saved anywhere, dashed outline); history
  pages back as you scroll; read markers move as messages come on screen; call log rows for `hfcp.call` messages.
- **Polls, lists, pins, send later** (spec §6.5, §6.14, §7.1), behind the paperclip and in a message's menu: a vote or a
  tick shows at once and is put back if the server refuses it; pinned messages have a line under the chat's name; what
  waits to be sent has a line above the message box, and the server sends it, also when the phone is off. In chats with
  someone whose server or network can't show one of these, the app doesn't offer it (`core/api/Features.kt`).
- **Bots** (§11.8, `screens/BotTools.kt`): the buttons under their messages, `/` in the message box for their commands
  (with a form for the options), and `@` to mention someone. Making and managing bots is on the web app.
- **Children's accounts** (§6.13, `screens/ChildrenScreens.kt`): a guardian gets a row above the chats and a
  notification when someone new waits for their yes, and Account › Children has the stage, rules, quiet hours, people
  and trusted adults. On the child's phone Account › Your rules says the same in plain words, with who set what and
  when. In quiet hours the message box says until when. The server enforces all of it; the app only shows it.
- **Accounts, for admins** (§6.10, §6.15, `screens/LimitsForm.kt`): who each account can talk to, its calls,
  attachments, bots and bridges, new people a day and messages an hour outside; what new accounts start with; and
  making an account a child's. The person sees their own limits under Who can message me.
- **Conversation info:** members, rename, add, remove, leave, the history setting (owners).
- **Account:** name, picture, password, your devices (sign one out), background delivery, sign out; after a crash,
  "Send crash log to…" (below).
- **With the app closed:** a foreground service keeps the WebSocket open (backoff, ping, reconnect when the network
  comes back, long-poll fallback) under a quiet "Connected" notification. It starts with the app and after a
  reboot; Account › "Only while open" turns it off. It pings every 25 s while the app is on screen or in a call, and
  every 3 minutes with only the service holding it (each ping wakes the radio). With the screen off, Android sleeps
  between network packets: the service keeps the processor awake for a minute after losing the connection and for ten
  seconds per message, and an alarm every quarter of an hour checks that a quiet connection is still alive
  (`delivery/KeepAwake.kt`). New messages post one notification per
  conversation (sender and text) with Reply and Mark read; nothing while that chat is on screen; read elsewhere
  clears it. A reply the server doesn't have within 9 s turns the notification into "Not sent: tap to retry" (same
  txn, so never twice).
- **Sends survive the app being killed:** text sends on their way are kept in `chat/outbox.json` and go again on the
  next start with their own txn (the server deduplicates). Files and disappearing messages aren't kept.
- **Crash log, no crash reporting:** the app keeps its last 3 crashes in `filesDir/crash.txt` (exception classes and
  stack frames only, never an exception's message). Account › "Send crash log to…" sends it as an ordinary message
  to a person you pick. Release builds keep R8's mapping in `app/build/mappings/<versionCode>.txt` to read the
  traces (`retrace`); keep those files with the release.
- **Calls:** voice and video from a chat's bar (when the server's discovery lists `calls`), a "Join" bar when a call is
  in progress, Call back on call rows. Incoming calls ring with the phone's ringtone, full screen over the lock screen
  (Answer, Decline), also with the app closed; ringing stops when another of your devices answers or declines, when
  the call ends, or after 45 s. In a call: one tile per device (a person on two devices shows twice, "Name (2)";
  your other device "You (other device)"), a ring around whoever speaks, mute, camera, flip, audio output (earpiece,
  speaker, Bluetooth, wired), hang up, End for everyone for the caller or a group owner, the earpiece's proximity
  sensor, picture-in-picture for video, and a green bar in the app while a call runs on another screen. The call runs
  in its own foreground service (phoneCall, microphone, camera) with Hang up on its notification. Call rows are worded
  for the reader ("Voice call · No answer", "You declined a voice call", "Missed voice call", "Video call · 5 s").
- **Voicemail:** when a call here isn't answered or is declined, and while it still rings, you can leave a message: record
  (three minutes at most), listen, redo, discard or send (`calls/VoicemailRecorder.kt`, WAV at 16 kHz). The microphone is on
  only while that dialog is on screen. The missed call and its voicemail are one notification with one sound. Settings ›
  Voicemail turns off being left messages.
- **Offline:** the last sync (conversations and their 50 latest messages) is kept as small JSON files in the app's
  no-backup storage, so the app opens instantly and works read-only offline. Sends wait and retry with the same
  `txn`, so a retry never sends twice.
- **Files** open in the phone's own app for them: Chat fetches the file from the server, over the address and
  certificate it uses itself, and hands on a copy that only that app may read (`MessageFiles.kt`). No other app is
  given a link.
- **What you were writing** (text, a reply, an edit, a file about to go) survives turning the phone and Android ending
  the app in the background.

## Layout

Kotlin Multiplatform, with an Android target (`jvmCommonMain` is what needs a JVM but not Android):

```
core/     common Kotlin (commonMain), unit-tested (commonTest; a few JVM-only tests in androidUnitTest): the API client
          (Ktor, engine supplied by the platform), models (kotlinx.serialization), the sync engine (WebSocket and
          long-poll), the store (events applied by seq, pending sends matched by device+txn, unread counts, §3.2
          addresses), timeline rows, notification bookkeeping, the cache format, the call rules (ringing, row wording,
          participants), times (kotlinx-datetime), and the host allowlist. androidMain: date names from java.time,
          Dispatchers.IO, a lock.
ui/       Compose Multiplatform, copied from Nilaya (package com.amolven.nilaya.ui): theme tokens and components;
          androidMain: the back handler.
screens/  Compose Multiplatform: sign-in, the conversation list, search, new chat and add member, conversation info,
          message rendering and the message actions sheet, on a `ChatHost` the app provides. androidMain: the
          24-hour setting and grapheme breaking.
app/      Android only: the session (Keystore, cache files, settings, `Chat` as the ChatHost), the OkHttp client and its
          allowlist interceptor, delivery (service, boot), notify, calls (the call's media on WebRTC, IceGuard, ringing,
          call service, CallStyle notifications, full-screen intent, audio routing, proximity, picture-in-picture, the
          call screen),
          and the screens that need the phone (the chat screen and composer with the photo and file pickers, account,
          the app shell)
```

## No third party

"A secure channel, not a wiretap": inside the protocol the app talks to its own HFCP server, calls included, and nothing
else. No Google services or FCM, no public STUN/TURN, no telemetry, analytics or crash
reporting, no remote fonts or CDNs, no region or cloud lookups, no link previews. Enforced in three places:

- **Host allowlist** (`core/.../net/HostAllowlist.kt`). Before sign-in only the host the person typed; signed in, the
  server's origins (the typed address and discovery's `api`: scheme, host and port); signed out, nothing. Calls' media
  goes to the same server's media ports over WebRTC (DTLS-SRTP), not through these HTTP clients. Two checks consult it: a Ktor plugin in core (every
  API request and the WebSocket, on any engine), and an OkHttp interceptor in the app (`session/Http.kt`) on the one
  shared client that the API, the WebSocket (calls' signalling included) and Coil's image loading all use. A refused request fails before
  any DNS lookup or connection and is logged (tag `HomewrenAllowlist`, scheme, host and port only). Neither client
  follows redirects, so nothing connects to a URL the checks didn't see.
- **The third-party list** (spec §5.4, `core/.../net/ThirdParty.kt`). The build copies `../spec/third-party-hosts.json`
  into core's resources (`hfcp/third-party-hosts.json`), so the app ships the spec's list and can't drift from it; the
  signed-in server's `GET /blocked-hosts` (its admin can add hosts, never remove or soften) is fetched after sign-in
  and on every reconnect, kept in the cache, and enforced as a union with the built-in one. An entry matches its
  domain and every subdomain; the most specific entry wins. Each category has an action:
  - **refuse** (vendor push, hosted messaging, big-tech platforms, public STUN/TURN and hosted media including
    LiveKit Cloud, telemetry, CDNs, hosted AI, big-tech services): refused like plaintext, even where the allowlist
    would allow it. A server typed at sign-in is refused before any request (the reason shows on the sign-in screen);
    so are a discovery `api`, any request (`ThirdPartyHostException`) and any ICE server. A
    refusal from either side (ours, or the server's `transport.third_party`; also `transport.insecure`) replaces the
    app with a blocking "Connection refused" screen.
  - **warn** (tunnels and VPN relays such as Tailscale, Cloudflare Tunnel or ngrok; third-party app hosting; cloud
    infrastructure such as AWS, Azure, Cloudflare): the operator's choice, so allowed, but the person is told who is
    in the path. Signing in to a server whose address or `api` is on a warned host, or whose discovery
    `third_party.warnings` reports a proxy in front of it, first shows a dialog
    ("Third party in the path": one row per provider such as "Through Tailscale · house.tail0c3a.ts.net", one line,
    the rest under "Read more"; Cancel / Sign in anyway), remembered per server and set of providers. A new warning after
    sign-in gets the same dialog once. While any warning applies, a
    small amber lock and "Through Tailscale" sit under the chat list's header and open the lock's sheet. The
    allowlist is unchanged: only the server's hosts, warned or not.

  The security texts are deliberately brief (`screens/.../ui/SecurityTexts.kt`): one or two short lines with an
  icon, the rest in a collapsed "Read more" that TalkBack announces as a button with its expanded state. Red
  ("Not secure": "{host} is an untrusted third-party server…") never names the company or the list's category in
  visible text; that technical detail is the last, muted line under "Read more".

  Account shows "Third parties refused" with the list's version and its refused and warned-about counts.
- **The security lock** (spec §5.4; `core/.../net/SecurityLock.kt` computes it, `screens/.../ui/SecurityLock.kt` draws
  it). It sits in the chat list's bar, every conversation's bar and the call screen, and on the refusal screen. Three
  states, each with its own shape and TalkBack label, so colour is never the only signal (Nilaya's success, warning
  and danger tokens):
  - **Secure** (closed lock): TLS to the server (which also carries calls), and nothing else applies.
  - **Third party in the path** (lock with a warning mark): any warning (a warned server, API or media host; the
    server's discovery `warnings`, deduplicated by (about, host) against the app's own checks), or a certificate
    that chains to a CA installed on the phone rather than one it came with. That last one is a judgment call: a
    household's own CA is a fine setup, but whoever holds it can mint a certificate for any name, so it is someone
    besides the server in the path. `session/TlsObserver.kt`, a network interceptor on the shared client, checks
    every handshake (API, WebSocket, images) against the phone's `user:` and `system:` CAs.
  - **Not secure** (open lock): plain http or ws (a test-mode server, debug build only), a server reporting test
    mode, a refused host, or a refusal on screen.

  Tapping the lock opens a sheet naming the server, the API (if elsewhere), calls (the server itself, with Calls
  profile v2), TLS for each, and each party in the path with the provider's name
  (`ts.net` is Tailscale, `trycloudflare.com` Cloudflare, `amazonaws.com` AWS…).
- **ICE servers.** Spec §6.9: there is no STUN or TURN at all, because media always goes phone → the HFCP server (its
  in-process SFU) → phones, and the phone reaches the server directly (UDP 7882, or ICE over TCP 7881). The plain
  WebRTC library adds no ICE servers of its own (its AAR was checked: no STUN/TURN or Google host strings, no
  dependencies, no permissions), and the app makes its one PeerConnection only from `calls/IceGuard.rtcConfig()`,
  whose list is empty; `IceGuard.check` empties any list it is given and logs what it drops. A TURN relay inside
  the server may come later; `IceGuard.allowedOnly` (own hosts only, never a listed one) is ready for it.
  `IceGuardTest` checks the configuration, that the engine (`calls/CallMedia.kt`) builds its PeerConnection only
  from it, and that no STUN or TURN URL appears in the engine's source.
- **The APK.** `:app:assembleRelease` runs the repository's `tools/check-third-party.py` on the release APK and fails
  on any public STUN/TURN host or known push, analytics, crash-reporting, CDN or font host (the bundled list's own
  entries inside `hfcp/third-party-hosts.json` excepted, and nothing else); `tools/check-no-google.sh`
  checks dependencies and sources for Google services and trackers. `checkCallPath` fails the release build when the
  APK's dex lacks `org.webrtc.PeerConnection`, `createPeerConnection` or `call.join`: R8 once stripped the whole call
  path (WebRTC is reached through JNI; `proguard-rules.pro` keeps it now).

## Certificates and plain http

The app trusts the system's CAs and CAs the person installed on the phone (`src/main/res/xml/network_security_config.xml`),
so both work: a public CA such as Let's Encrypt (nothing to set up on the phone), or a household's own CA whose root
certificate is installed under Settings › Security › Encryption & credentials › Install a certificate.

The release build refuses plain http for every host, so it can't be talked down from https; only the debug build
(`src/debug/res/xml/`) can use a test-mode server. The sign-in screen says so when an `http://` address is typed
into a release build. `./gradlew :app:assembleRelease` makes an unsigned APK, to sign with your own key
(`apksigner`), unless these four are set in `~/.gradle/gradle.properties` (or `-P`, or the environment), when it signs
`app-release.apk` itself:

```
HOMEWREN_RELEASE_STORE_FILE=/path/to/homewren-release.jks
HOMEWREN_RELEASE_STORE_PASSWORD=…
HOMEWREN_RELEASE_KEY_ALIAS=homewren
HOMEWREN_RELEASE_KEY_PASSWORD=…
```

The build never makes a key. `versionCode` is `HOMEWREN_VERSION_CODE` if set, else the number of commits on HEAD; each
release must have a higher one than the last, or phones refuse the update.

A server's own certificate at a home address (spec §4.1) is the one exception to the system's CAs: the app pins its
public key, learned from the server over a trusted connection, from a pairing code, or after the person compared the
server's code. There is no "accept anyway". Account › Works without internet shows the addresses; docs/12-LOCAL-ACCESS.md
has the server side.

## De-Googled phones

Nothing needs Google Play services. Background delivery is the app's own foreground connection to your server (a
WebSocket with a quiet "Connected" notification), not FCM. Incoming calls use a full-screen notification: on
GrapheneOS, and on Android 14+ generally, a sideloaded app may not get the full-screen intent permission by default;
the app asks once and Account has a row for it (Settings › Apps › Chat › Full screen notifications).

## Kotlin Multiplatform and an iOS port

Only the Android target is declared (owner's decision: iOS is planned for later if someone wants to contribute). An
iOS port adds `iosArm64()` and `iosSimulatorArm64()` to `core`, `ui` and `screens` and writes:

- **core** (`src/iosMain`): `ioDispatcher` (Dispatchers.IO), `systemDateNames()` (NSDateFormatter: weekday and month
  names, AM/PM, the short time style), `Lock` (NSRecursiveLock or atomicfu), `builtInThirdPartyJson()` (copy
  spec/third-party-hosts.json into the bundle as core/build.gradle.kts does for Android); the Ktor engine (`ktor-client-darwin`)
  configured with `Hfcp.configure(HostAllowlist.app)`; an `Upload` that opens a picked file as a kotlinx-io `RawSource`;
  `readFixture` for the tests.
- **ui**: `PlatformBackHandler` (a no-op, or the navigation controller's back).
- **screens**: `use24Hour()` (the locale's `j` skeleton), `firstGrapheme` (`rangeOfComposedCharacterSequence`).
- **An iOS app** (Swift or Compose host): a `ChatHost` (what `app/session/Chat.kt` does: session storage in the
  Keychain, the cache files, sign-in and sign-out, calling `HostAllowlist.app.beforeSignIn/signedIn/clear`), the chat
  screen and composer (photo and file pickers), account settings, notifications, and calls: WebRTC's iOS framework
  with CallKit, ringing and signalling over the app's own WebSocket (`call.*` frames, §6.9), and the same ICE rule
  (hand every peer connection an empty ICE server list),
  plus the third-party warning dialog and indicator (`ChatHost.thirdPartyWarnings`, `warningsAcknowledged`).
  Background delivery on iOS needs a self-hosted push path (see UnifiedPush below; APNs goes through Apple, which the
  rule forbids), so an iOS app delivers only while open until that exists.

## Seams

- **UnifiedPush:** `delivery/Delivery.kt` has a `BackgroundDelivery` interface with the foreground service as its one
  implementation. A UnifiedPush one would register the endpoint with the server and call `Chat.onPushMessage` on a
  push (ids only, §6.7), but only with a self-hosted distributor (for example ntfy on the same server, one of the
  server's `HOMEWREN_PUSH_HOSTS`): a distributor run by anyone else would be a third party, and the endpoint's host must
  also pass the host allowlist.
