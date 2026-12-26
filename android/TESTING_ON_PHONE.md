# Testing on a phone

None of this was run on a phone. What an emulator could show was tried (below), it compiles (debug and release), the
unit tests pass (including one against a real Homewren server over the WebSocket, the call rules, the host allowlist and the ICE
guard), lint has no errors, and both checks pass (no Google services; no third-party host in the release APK).
This list is what only a phone can confirm. Each item says what to do and what should happen.

## Tried on an emulator (25 December 2026)

Android 11, the plain AOSP image without Google services, against a real Homewren server with its own certificate:
- signing in with the home's own certificate and its code; chats, sending, replying from the notification
- offline and back; three hours away and back, also on mobile data only; a restart; an update over the installed app
- messages arriving with the screen off and Android in deep sleep (`dumpsys deviceidle force-idle`): within 5 seconds
- attaching and opening pictures and files, saving to the phone
- turning the phone, and Android ending the app: what was being written or attached is still there
- dark mode; calls that ring (full screen over the lock screen, a banner in use), missed calls, voicemail in the chat

**Calls only partly.** The emulator's microphone stops Android's own sound service, so a normal call never got past
"Connecting…" there; the app gives up and says so. With a throwaway build that leaves the microphone and speaker out,
the phone's side connected to the server once and sound packets arrived, just as the app's time ran out (it was 20
seconds, now 30). So no call was held, heard or seen on it: **try calls first on a real phone.** Playing a voicemail
wasn't tried either.

**Not shown by it:** a real radio and battery, the makers' own power saving (Samsung's "Sleeping apps"), Bluetooth,
the earpiece and proximity sensor, a real camera and microphone, how fast anything is.

To run it: `emulator -avd <name> -no-window -gpu swiftshader_indirect`, a build with
`./gradlew :app:assembleDebug -Phomewren.abi=x86_64` (only for this: normal builds are for phones), and from inside it the
computer is `10.0.2.2`: start Homewren with `HOMEWREN_LOCAL_LISTEN=:8444 HOMEWREN_LOCAL_URLS=10.0.2.2 HOMEWREN_MEDIA_IPS=10.0.2.2` and
sign in to `10.0.2.2:8444`. Without hardware virtualisation (`/dev/kvm`), set `ANDROID_I_WANT_MY_TCG=yes`, add
`-accel off -cores 1`, and allow five minutes for the start.

## Before you start

- Build and install: `./gradlew :app:assembleDebug`, then
  `adb install -r app/build/outputs/apk/debug/app-debug.apk`. The **debug** build is the one that can talk to a
  test-mode server over plain http (the USB cable option and option (a) below); the release build refuses http
  entirely.
- If the old app (`com.amolven.hcp`) is on the phone, sign out in it and uninstall it first: both are called "Chat",
  and nothing moves from one to the other ([README.md](README.md), Build).
- A server the phone can reach (Homewren carries calls itself): see "Server for phone testing" below.
- A second account signed in on the web client (or a second phone), to send messages and calls to the phone. For the
  group call check, a third (another browser profile works).
- Phone settings to flip during the checks: dark theme, font size and display size (largest), 24-hour time,
  landscape, airplane mode, battery saver.

## Server for phone testing

The phone needs to reach Homewren on the laptop: its API and WebSocket (which also carries call signalling), and its
media ports for calls, 7882/udp and 7881/tcp. Nothing else runs. All options run from the repo root with Postgres up
(`podman-compose up -d db`) and Go on the path (`export PATH=$HOME/.local/go/bin:$PATH`).

**Calls need a direct path to the server's media ports.** There is no STUN or TURN at all (spec §6.9): every call's media
goes phone → Homewren (its built-in SFU) → the other phones, and the app hands WebRTC an empty ICE server list. So the
phone must reach Homewren itself, at the address it announces (`HOMEWREN_MEDIA_IPS`; by default the laptop's IPv4
addresses): UDP 7882 first, and ICE over TCP on 7881 as the fallback when UDP is blocked. On the LAN that is the server's LAN IP; over WireGuard or Tailscale it is
the server's tunnel IP; on a public domain it is your public IP with both ports forwarded. If the API works but calls
stay on "Connecting…" and then fail, that address or those two ports are the problem. A TURN relay on the operator's
own server (for networks that block everything but 443) may come later; never a public one.

The app contacts nothing but the server it signed in to ("No third party"
in [README.md](README.md)). The USB cable option and options (a) to (c) keep the whole path between the phone and your own machine: prefer
them. Option (d), a hosted tunnel such as Tailscale or Cloudflare Tunnel, works, but the provider is in the path
(its relays can carry the traffic, and its coordination server knows your devices), so the app shows a warning for
it (spec §5.4: tunnels are "warn", not "refuse").

### USB cable: `adb reverse` to localhost, debug build only (the simplest)

With the phone plugged in and USB debugging on, `adb reverse` makes the laptop's ports appear on the phone's own
`localhost`: the traffic goes over the USB cable, never over a network. No Wi-Fi, firewall or certificate to set up.

```
adb reverse tcp:8080 tcp:8080              # the API and WebSocket (call signalling too)
adb reverse tcp:7881 tcp:7881              # call media, ICE over TCP

DATABASE_URL='postgres://homewren:homewren@localhost:5432/homewren?sslmode=disable' \
HOMEWREN_PUBLIC_URL=http://localhost:8080 HOMEWREN_MEDIA_IPS=127.0.0.1 \
go run ./cmd/homewren -insecure-plaintext-for-testing
```

On the phone, with the **debug** APK, sign in to `http://localhost:8080`. Homewren is still in test mode (it needs the
flag, as always), but because the address is a loopback address the app shows the connection like a normal secure
one: a green lock, and no red "test mode" banner. That is spec §5.4's loopback test-mode display exception, there so
other features can be tested without the red in the way; loopback traffic never leaves the device, which is also why
browsers treat localhost as a secure context. It is a testing aid, not a security claim. Only `localhost`,
`127.x.x.x` and `[::1]` count: a LAN address such as `192.168.0.42` stays red (option (a)).

`adb reverse` carries TCP only, so calls can't use UDP 7882: their media falls back to ICE over TCP on 7881, which
`HOMEWREN_MEDIA_IPS=127.0.0.1` announces at the phone's own loopback. The forwards last until the cable is unplugged or
adb restarts; `adb reverse --list` shows them, `adb reverse --remove-all` drops them.

### (a) Same Wi-Fi: LAN test mode, plain http, debug build only

```
LAN_IP=$(ip -4 route get 1.1.1.1 | awk '{for (i=1;i<NF;i++) if ($i=="src") print $(i+1)}')
echo "$LAN_IP"                             # e.g. 192.168.0.42

DATABASE_URL='postgres://homewren:homewren@localhost:5432/homewren?sslmode=disable' \
HOMEWREN_LISTEN=0.0.0.0:8080 HOMEWREN_PUBLIC_URL="http://$LAN_IP:8080" HOMEWREN_MEDIA_IPS="$LAN_IP" \
go run ./cmd/homewren -insecure-plaintext-for-testing
```

If the laptop's firewall is on, open the ports to the LAN only, e.g. with ufw:

```
sudo ufw allow from 192.168.0.0/16 to any port 8080 proto tcp
sudo ufw allow from 192.168.0.0/16 to any port 7881 proto tcp
sudo ufw allow from 192.168.0.0/16 to any port 7882 proto udp
```

On the phone (same Wi-Fi), with the **debug** APK, sign in to `http://192.168.0.42:8080` (your `$LAN_IP`, typed with
`http://`). The red "test mode" banner shows the whole time: that's expected. `HOMEWREN_PUBLIC_URL` matters: without it
the server tells the phone its address is `localhost`; `HOMEWREN_MEDIA_IPS` keeps call media on the Wi-Fi address.

### (b) Self-hosted WireGuard: away from home, nobody in between

WireGuard on the home server (or the laptop), and the WireGuard app on the phone (from F-Droid; it needs no Google
services). The phone's packets go straight to your router's public address: no relay, no coordination server. The
router forwards one UDP port (51820 here) to the server.

```
# On the server: keys, then wg0 as 10.8.0.1 with the phone as its one peer
wg genkey | tee server.key | wg pubkey > server.pub
wg genkey | tee phone.key | wg pubkey > phone.pub
sudo tee /etc/wireguard/wg0.conf >/dev/null <<EOF
[Interface]
Address = 10.8.0.1/24
ListenPort = 51820
PrivateKey = $(cat server.key)

[Peer]
PublicKey = $(cat phone.pub)
AllowedIPs = 10.8.0.2/32
EOF
sudo wg-quick up wg0
```

In the phone's WireGuard app, add a tunnel by hand: interface address `10.8.0.2/24` and the private key from
`phone.key`; one peer with the public key from `server.pub`, endpoint `<your public address or your own dynamic DNS
name>:51820`, allowed IPs `10.8.0.0/24` (only the server goes through the tunnel). Then run option (a) with
`LAN_IP=10.8.0.1`, open the ports to `10.8.0.0/24` instead of the LAN, and sign in to `http://10.8.0.1:8080` with
the debug build. Afterwards: `sudo wg-quick down wg0`.

For the release build, give Homewren a certificate the phone trusts. Either your own CA (made with `openssl` or
`step-ca`): install its root certificate on the phone under Settings › Security › Encryption & credentials ›
Install a certificate › CA certificate (the app trusts CAs you install), and run Homewren with `HOMEWREN_TLS_CERT` and
`HOMEWREN_TLS_KEY` for a certificate naming `10.8.0.1` or a name that resolves to it, and `HOMEWREN_MEDIA_IPS=10.8.0.1`. Or use option (c)'s public certificate over the tunnel.

### (c) A public domain, a reverse proxy and a public-CA certificate

The deployment in `docker-compose.yml` and `deploy/Caddyfile`, with real hostnames instead of `localhost`:
`chat.example.org { reverse_proxy homewren:8080 }`. Caddy gets certificates from Let's Encrypt; a public CA is fine
under the rule, and every phone trusts it. Point the name at your public address; forward 443/tcp to Caddy, and
7881/tcp and 7882/udp to Homewren itself (media never goes through the proxy); set `HOMEWREN_MEDIA_IPS=<your public IP>`
(Homewren has no STUN, so it can't find that address by itself) and `HOMEWREN_PUBLIC_URL=https://chat.example.org`. Either
build works; sign in to `chat.example.org`. Don't put the server behind a CDN or cloud proxy (Cloudflare's orange
cloud, CloudFront): it would end TLS and see every message, and the app warns about it (the server reports the
proxy's headers in discovery).

### (d) Tailscale (or Cloudflare Tunnel): works, but the provider is in the path

Easiest away from home, with real certificates, but Tailscale's coordination server sees your devices and its DERP
relays can carry the traffic when a direct path fails. The app says so: signing in to a `*.ts.net` name shows "Third
party in the path" once (Cancel / Sign in anyway), the lock turns amber, and a small "Through Tailscale" line stays
under the chat list's header; tap either for the explanation. That is expected; the self-hosted options above avoid it.

Needs Tailscale on the laptop and the phone, in the same tailnet, with MagicDNS and HTTPS certificates turned on in
the tailnet's admin console (DNS page).

```
# The laptop's tailnet name and address
TS_NAME=$(tailscale status --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["Self"]["DNSName"].rstrip("."))')
TS_IP=$(tailscale ip -4)
echo "$TS_NAME $TS_IP"                     # e.g. laptop.tail1234.ts.net 100.101.102.103

# A real certificate for that name (Let's Encrypt through Tailscale); writes $TS_NAME.crt and $TS_NAME.key here
sudo tailscale cert "$TS_NAME" && sudo chown "$USER" "$TS_NAME".crt "$TS_NAME".key

# Homewren with TLS on 8443, call media announced at the tailnet address
DATABASE_URL='postgres://homewren:homewren@localhost:5432/homewren?sslmode=disable' \
HOMEWREN_LISTEN=:8443 HOMEWREN_TLS_CERT="$TS_NAME.crt" HOMEWREN_TLS_KEY="$TS_NAME.key" \
HOMEWREN_PUBLIC_URL="https://$TS_NAME:8443" HOMEWREN_MEDIA_IPS="$TS_IP" \
go run ./cmd/homewren
```

On the phone, sign in to `laptop.tail1234.ts.net:8443` (your `$TS_NAME`; no `https://` needed). Either build
works. Call media goes to `$TS_IP` on 7882/udp or 7881/tcp inside the tailnet.

A Cloudflare Tunnel (`cloudflared`, a `*.trycloudflare.com` or your own name routed through Cloudflare) also works
for the API, with the same warning, and Cloudflare ends TLS so it can read the traffic. It carries no UDP, so calls
still need a direct path to Homewren's 7882/udp or 7881/tcp.

## De-Googled phones

The app needs no Google services: test it on GrapheneOS, /e/OS or LineageOS without gapps as on any other phone.

- [ ] Install and sign in: nothing asks for Google Play services, and nothing fails without them.
- [ ] Messages arrive with the app closed: background delivery is the app's own foreground connection to your
      server (the quiet "Connected" notification), not FCM.
- [ ] Incoming calls ring full screen. GrapheneOS (and Android 14+ in general) may not grant a sideloaded app the
      full-screen intent permission: if a call only shows as a heads-up notification, turn on Settings › Apps ›
      Chat › "Full screen notifications" (the app offers this once after the first call, and Account keeps a "Show
      calls on the lock screen" row while it's off).
- [ ] GrapheneOS's Network permission: the app needs it on, and nothing more (no Sensors needed except for the
      earpiece proximity check; turning Sensors off only keeps the screen on during voice calls).
- [ ] With a connection log (a firewall app such as RethinkDNS, or your router's log): during sign-in, a chat, a
      photo and a call, the only host contacted is your server (its API, WebSocket and media ports), and no STUN request
      (UDP 3478 or 19302) leaves the phone during a call.

## Signing in

- [ ] The icon in the launcher, the permission prompts and Settings › Apps all say "Chat".
- [ ] Type a bare address (`chat.home.example`): the app uses https. It never tries http on its own.
- [ ] Type `http://<laptop-ip>:8090` for a test-mode server: a red "test mode" note shows under the form, and after
      signing in a red banner stays at the top of the chat list.
- [ ] Over the USB cable option, type `http://localhost:8080`: the server card shows a green "Secure connection", no
      test-mode note; after signing in, no banner and a green lock (its sheet says "on this device (loopback, test
      mode)"). A call connects (media over TCP 7881).
- [ ] On a server with open registration, "Create an account" shows; creating one signs you in.
- [ ] Wrong password: a plain message, nothing else changes.
- [ ] On the web, Account › devices lists the phone by its model (e.g. "SM-S908B").
- [ ] Revoke the phone from the web's device list: within seconds the phone shows the sign-in screen with "This
      phone was signed out on the server…", server and username filled in, and its notifications gone.
- [ ] Sign out from Account: back at sign-in; on the web the device is gone.
- [ ] Type a refused host (e.g. `chat.googleapis.com`): "Sign in" stays off; a red open lock and "… is an untrusted
      third party. Chat won't connect." with a collapsed "Read more" (TalkBack: a button, "Collapsed"/"Expanded").
      Nothing is sent (a connection log shows no lookup).
- [ ] Sign in over option (d) (`*.ts.net`): the "Third party in the path" dialog shows once ("Through Tailscale ·
      …ts.net", one line, Read more; Cancel / Sign in anyway); signing in again to the same server doesn't ask
      again. The amber "Through Tailscale" line shows under the chat list's header and opens the lock's sheet. Over
      (a) to (c) neither appears.
- [ ] Account shows "Third parties refused · list 2026-12-14.2 · N refused, M warned about".
- [ ] **The security lock**, in the chat list's bar, each chat's bar and the call screen. With TalkBack on, it reads
      "Security: Secure", "Security: Third party in the path" or "Security: Not secure". Tap it: a sheet names the
      server, calls (the same server), TLS for each, and anyone in the path.
  - [ ] Option (c) with a Let's Encrypt certificate: a green closed lock, "Secure".
  - [ ] Option (d) over Tailscale: an amber lock with a warning mark; the sheet says "Through Tailscale ·
        laptop….ts.net".
  - [ ] Option (b) with your own CA installed on the phone: amber, and the sheet says the certificate comes from a CA
        installed on this phone.
  - [ ] Option (a), plain http with the debug build: a red open lock, "Not secure". The refusal screen also shows it.
  - [ ] The USB cable option (`http://localhost:8080`): a green closed lock, "Secure" (the loopback test-mode
        exception).
  - [ ] With grayscale on (Settings › Accessibility › Color correction › Grayscale), the three locks still look
        different.
- [ ] Against a server that answers `transport.third_party` (e.g. reached through a proxy on a refused host): the
      app shows the blocking "Not secure" screen (red open lock, "… is an untrusted third-party server…", Read more),
      with only Try again and Sign out.

Renders of these screens made on the computer (dark theme, Pixel 7 size; video frames are placeholders) show what to
expect: `HOMEWREN_SHOTS_DIR=<dir> ./gradlew :app:testDebugUnitTest --tests '*ScreenshotsTest*'` (see README.md).
They go through the app's own window setup, so the phone should match them. If it doesn't, take a screenshot and
compare; things to look at:

- [ ] **Light and dark:** switch the phone between light and dark mode: the app follows, and the status bar's clock
      and icons stay readable (dark on the light app, light on the dark one). Nothing sits under the status bar or
      the navigation bar, and there is no extra gap above or below.
- [ ] **Calls in a light phone:** with the phone in light mode, a call screen is dark with light status bar icons,
      and answering over the lock screen doesn't flash white.
- [ ] **Font:** text is Roboto even if your phone's maker sets another system font (the app bundles it).
- [ ] **Starting up:** opening the app with the server reachable shows no "Connecting…" banner (it appears only if
      connecting takes more than two seconds); the first launch shows grey placeholder rows until the list arrives.

## Chats and conversations

- [ ] The list shows avatars (or initials), titles (the other person's name for a direct chat), last message,
      time and unread counts; it re-sorts as messages arrive.
- [ ] New chat › a person: opens the direct chat (the same one again if it exists). Group: pick two or more,
      optional name, create.
- [ ] Send text; it shows at once, faded, then solid. Send from the web: it arrives at once.
- [ ] Typing on the web shows "…" at the bottom; typing on the phone shows on the web.
- [ ] Long-press (or tap) a message: quick reactions, + (any emoji from the keyboard), Reply, Copy, Edit (your
      own), Delete (your own, or as an owner; asks first). The web sees each change.
- [ ] Reply: the quote shows in the bubble; tapping it scrolls to the original (paging back if needed).
- [ ] Disappearing toggle (timer icon): the field outlines in blue; sent messages have a dashed outline and
      "Disappearing · not saved"; they're gone after the app restarts.
- [ ] Scroll up in a long chat: older messages load; at the start, "This is the beginning of the conversation."
- [ ] "Seen" under your last message once the other person reads it; "Seen by …" in a group.
- [ ] Search: results from all chats; tapping one opens the chat at that message, highlighted.
- [ ] Info: rename, add someone, remove someone (owner), history setting (owner), leave.
- [ ] Account: change name and picture (photo picker), change password, sign out another device.

## Polls, lists, pins, send later

- [ ] Paperclip › Poll: ask something with two choices; vote on the phone and the web: both show both votes at once.
- [ ] Paperclip › List: add, tick and clear items on both sides; the keyboard's Done adds the item and stays open.
- [ ] Long-press a message › Pin: the line under the chat's name shows it, a tap jumps to it.
- [ ] Write something, paperclip › Send later, a few minutes ahead; turn the phone off: the web gets it in time.

## Bots

- [ ] In a chat with a bot, type `/`: its commands show over the message box; pick one, fill it in, Run: it answers.
- [ ] Press a button under a bot's message; type `@`, pick someone: the web shows the mention in bold.

## Children's accounts and limits

Use an account made for this: while a child's account exists, nobody can sign up on the server.

- [ ] As an admin, Account › Accounts › a person › Make it a child's account, with yourself as guardian.
- [ ] The child starts a chat with someone on another server: the guardian's phone shows a notification and a row above
  the chats; Approve opens the chat on the child's phone.
- [ ] Set quiet hours around now: the child's message box says until when, and no call rings, except from a guardian.
- [ ] Account › Accounts › a friend's account › Fill in for a friend, Save: that phone offers no calls or attachments
  where they were taken away.

## Calls

- [ ] A chat shows a phone and a video button in its bar (only when the server has calls on, `HOMEWREN_CALLS`, the default). The first
      call asks for the microphone (and the camera for video) and Bluetooth "nearby devices"; deny the microphone
      once: a dialog explains and offers Settings, and no call starts.
- [ ] **Incoming, screen locked, app closed:** swipe the app away, lock the phone, call it from the web. The screen
      turns on with the full-screen incoming call over the lock screen, the phone's own ringtone loops and it
      vibrates. Answer: the call connects without unlocking first.
- [ ] Same with the phone unlocked on the home screen: a call notification drops down with Decline and Answer.
- [ ] Android 14+: after the first call, the app offers "Show calls on the lock screen" once (and Account › keeps a
      row for it while it's off). With it off, incoming calls are a heads-up notification instead of full screen.
- [ ] **Answer elsewhere:** sign the same account in on the web too; call from a third account. Both ring; answer on
      the phone: the web stops ringing. Again, answer on the web: the phone stops ringing within a couple of
      seconds. Decline on the web: the phone stops ringing.
- [ ] Decline on the phone: the caller sees "Declined"; the chat shows "You declined a voice call".
- [ ] Let it ring out: it stops after 45 s; the chat shows a red "Missed voice call" row and a missed-call
      notification. On the caller's side the row reads "Voice call · No answer" (or "· Cancelled" if they hung up
      first). Tap **Call back** on the row: a call of the same kind starts.
- [ ] **Earpiece and proximity:** in a voice call, the sound comes from the earpiece; hold the phone to your ear: the
      screen goes off, and comes back when you take it away. The audio button switches to Speaker and back.
- [ ] **Bluetooth headset:** connect one before a call: the call uses it. Connect or disconnect during a call: the
      audio follows; the audio button lists it by name.
- [ ] Wired headphones (if you have a USB-C adapter): the call switches to them.
- [ ] **Incoming call buttons:** Decline is a red circle with the handset lying flat (no cross); Answer is green with
      the handset; a video call also offers Voice only and Video.
- [ ] **Voice call looks like a phone call:** their large picture in the middle, name and "Ringing…" then the time;
      the lock pill at the top; one row near the bottom: Mute, the audio route (its icon shows Bluetooth when a
      headset is in use), Video, and the red End. No tile of your own.
- [ ] **Video:** start a video call: the other side's video fills the whole screen, under the status and navigation
      bars; your camera is a small picture top right (mirrored for the front camera). Drag it: it settles in the
      nearest corner. The name and time sit small at the top; the controls are one dark pill of small round buttons
      at the bottom (mute, camera, flip, audio route, red hang-up). Tap the screen: both fade away and your picture
      moves into the freed corner; tap again to show them; they hide by themselves after 4 s. Flip switches to the back
      camera; Camera off shows your avatar to the other side; when they turn their camera off, their large picture
      shows instead, as in a voice call.
- [ ] Hang up after a while: "Call ended · 2:14" (the call's length) for a moment, then back to where you were.
- [ ] Press Home during a video call: the call shrinks to picture-in-picture; tap it to come back.
- [ ] Press back (or the arrow at the top left) during a voice call: the chats show a green bar "Tap to return to call ·
      1:23" with who it's with; the ongoing call notification has Hang up. Both work; the call keeps going with the screen off.
- [ ] **Group call with three people:** start a call in a group; two others join from the web. Three tiles with the
      right names; the speaker's tile gets a blue ring. Sign your own account in on the web and join there too: that
      tile reads "You (other device)".
- [ ] In a group call you started (or own), ⋯ › End for everyone hangs up every device. "Leave" leaves the others in.
- [ ] A chat with a call in progress that this phone isn't in shows "Voice call · 2 in the call · Join".
- [ ] Turn on airplane mode in the middle of a call: the call ends on the phone within about half a minute
      ("Disconnected"), and the others see you leave.
- [ ] **Battery after an hour idle:** with background delivery on and no calls, leave the phone an hour with the
      screen off; Settings › Battery shows Chat using little (the WebSocket only). Then call it: it still rings.

## Images from the gallery

- [ ] Attach › Photo or video: the system photo picker opens (no storage permission asked). The preview shows
      above the field; add a caption; send. The phone shows the picture at once, then the server's thumbnail.
- [ ] Tap the picture: full screen, pinch and double-tap zoom, back closes it.
- [ ] Attach › File: a PDF arrives on the web; tapping it on the phone opens it in another app.
- [ ] A file bigger than the server's limit: a message says so before uploading.
- [ ] Leave the app for a day, come back, open an old picture: it still loads (signed URLs refreshed).

## Notifications with the app closed

- [ ] First start after signing in: Android asks for notification permission. Allow it.
- [ ] A quiet "Connected" notification sits in the shade (lowest importance, no sound, no status-bar icon on most
      phones). Its text follows the connection: Connected, Connecting…, Offline.
- [ ] Leave the phone alone for an hour, screen off and not charging, then send from the web: it notifies within
      seconds, at the latest after a quarter of an hour.
- [ ] Swipe the app away from recents, lock the phone, send from the web: a notification arrives within seconds,
      with the sender's name and text; a group shows the group name.
- [ ] Several messages: one notification per conversation, lines stacked.
- [ ] With that chat open on the phone: no notification. With another chat open: it does notify.
- [ ] Read the chat on the web: the phone's notification goes away.
- [ ] Reboot the phone and don't open the app: the "Connected" notification comes back, messages notify.
- [ ] Account › "Only while open": the "Connected" notification goes; nothing notifies with the app closed.
      Back to "Stay connected": it returns.

## Reply from a notification

- [ ] Reply on the notification, type, send: the reply shows in the notification, then the notification clears;
      the web shows the reply once (never twice, even on a flaky network).
- [ ] Mark read on the notification: it clears, the web shows "Seen", the chat's unread count drops.
- [ ] With the app swiped away and the service off ("Only while open"): Reply still sends.

## Battery and the foreground service

- [ ] Account › "Let it run in the background" opens Android's battery prompt; allow it. On the S22 also check
      Settings › Apps › Chat › Battery is "Unrestricted" and the app isn't in "Sleeping apps".
- [ ] Leave the phone overnight on Wi-Fi with the service on: Settings › Battery shows a small share for Chat
      (it pings every 25 s; the radio wakes for it). Messages sent in the night notified.
- [ ] Battery saver on: messages still arrive (perhaps later); no crash.

## Airplane mode and back

- [ ] Airplane mode with the app open: a "Offline: showing what's saved" banner; chats and recent messages are
      still there. Send a message: it shows "Not delivered yet, retrying".
- [ ] Airplane mode off: within a few seconds the banner goes, the waiting message is sent once, and messages
      sent meanwhile from the web appear.
- [ ] Switch Wi-Fi to mobile data: it reconnects by itself.
- [ ] Turn the phone while a text is half written, a file is attached or a photo is open: it stays.
- [ ] Airplane mode, force-stop the app, open it: it opens at once with the saved chats.

## No internet at home

Needs a server with local access on (docs/12-LOCAL-ACCESS.md) and a phone that opened the app since. None of this has
been checked on a real phone yet.

1. Unplug the router's internet cable, keep the Wi-Fi. Within some seconds the lock sheet says "Connected directly to" and the address.
   Send, receive, open a photo, make a call. Repeat with mobile data on: the app must stay on the Wi-Fi.
2. Repeat with WireGuard on, routing only the VPN's addresses, then with a tunnel that carries everything: the app
   should say that the VPN is in the way instead of only "offline".
3. During a call, turn the VPN off and on: the call goes on after some seconds or ends with a message.
4. Sign out, and sign in to `<LAN address>:8443`: the app shows the server's code to compare. Then with a pairing code.

## Looks

What the renders on the computer can't prove; check these on the phone itself (screenshots into the scratchpad's
`phone-shots/` are the ground truth when comparing with the renders).

- [ ] Light and dark theme: colours match the Nilaya apps; bubbles readable in both.
- [ ] **3-button navigation** (Settings › Display › Navigation bar › Buttons): no white or grey band behind the
      buttons on any screen, in light and in dark; the app's own background shows through, as with gestures.
- [ ] **Sheets and dialogs:** the lock's sheet, message actions (long-press a message) and the audio route picker
      reach the bottom edge of the screen, their own colour under the navigation bar, with no dimmed strip below
      them; the navigation bar's buttons stay visible over them. Dialogs (Delete, the amber sign-in dialog) sit in
      the middle over a dimmed app and close on a tap outside.
- [ ] **The composer** runs to the bottom edge, its colour under the navigation bar; with the keyboard open it sits
      right on top of the keyboard, with no gap and no strip of background below it.
- [ ] **Press feedback:** tapping a chat row, a button or an icon shows a soft tint of the text colour (no grey
      Material ripple); selecting text shows teal handles and a teal highlight (not blue); autofill on the sign-in
      fields highlights in the soft accent (not yellow).
- [ ] **Notices:** "You were removed from …" and the attachment-with-disappearing-messages note show as a dark pill
      above the composer in the app's own font, not an Android toast. (With the app in the background a removal
      still shows the system toast.)
- [ ] **Photo viewer:** opens full black edge to edge, light status-bar icons, the close and share buttons clear of
      the status bar and the camera cutout.
- [ ] **Largest font size and display size** (Settings › Display › Font size and Display size, both at the end):
      nothing clipped; chat titles keep a readable width next to the bar's icons; the composer grows; side-by-side
      dialog buttons stack (main one on top) instead of cutting a label; the quick reactions shrink to fit, + stays
      on screen; the test-mode banner wraps.
- [ ] The splash on a cold start is the window background (dark or light as the phone), with no white flash.
- [ ] Landscape: the chat stays readable (bubbles don't stretch the full width); the keyboard doesn't cover the
      composer.
- [ ] TalkBack: icon buttons say what they do ("Send", "Attach a photo or file", "Conversation info").
- [ ] The launcher icon (a white speech bubble on blue) sits with the Nilaya icons; themed icons on Android 13+
      use the monochrome layer.
