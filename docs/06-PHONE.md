# Phone numbers (Lines profile)

Phone numbers are the one network individuals can't plug into: it's either an enterprise API priced per message or an ad-filled app. Two backends, both ending as ordinary conversations (`origin.net = "tel"`).

## 1. Relay phone (the main idea)
A cheap rooted Android phone sits at a relative's home on a UPS with an ordinary local plan (for example Jio in India). It stores nothing; every text and call passes to the home server over an outbound connection (no ports opened at the relative's home). From Canada you text and call local numbers as a local number.

Same app, second mode: **your own phone as a line.** Set it as the default SMS app on the phone in your pocket; every text is backed up to the server, and you can reply from any device and forward to any chat. No root needed for texts.

### What's solved and what isn't
- **Texts:** solved without root. Open-source gateways already do it and are good references: SMS Gateway for Android (capcom6/android-sms-gateway, Kotlin, webhooks), textbee, httpSMS.
- **Call audio:** reading it needs system privileges. The `VOICE_CALL` audio source requires `CAPTURE_AUDIO_OUTPUT`, which only system or privileged apps get (BCR does it as a system app via root; some Android 12+ phones expose it to the ADB shell user, as JemRec shows).
- **Injecting the far side's voice into a cellular call:** no public API. Plan for root plus audio HAL work, or fall back to hardware: a Raspberry Pi with an LTE module that has USB audio (Quectel EG25-G class).

### Hardware notes
- A feature phone can't run the relay app; the cheapest rootable Android can.
- In India it needs 4G VoLTE (Jio has no 2G or 3G network).
- Keep the battery in (many phones won't boot without one) and cap charging at about 60% to avoid swelling on permanent power.

### Legal note (not legal advice)
India's Telecommunications Act 2023 treats routing international calls into the local network with unauthorised equipment as an offence. Enforcement targets commercial SIM-box rackets, and one family relaying its own calls is a grey area, not a cleared use. Note that the SIM is registered to the relative, so the relative carries the risk. In Canada and the US the same setup is at most a carrier terms-of-service issue. Ship call relaying with a per-country note; texts are lower-risk but not explicitly cleared.

## 2. Provider numbers (built: the `homewren-phone` bridge)
Port or rent a Canadian or US number at Telnyx, Twilio or VoIP.ms (or any SIP provider, calls only) and use it in the HFCP apps: calls, voicemail, texts and pictures. It is an ordinary external bridge in the bridges repo (`homewren-bridges/phone`), not part of the core. Setup for each provider, costs with sources and the systemd unit are in its README. Tested against fake providers only so far.

### Nothing reachable from the internet
The normal mode, not a fallback: the server may have no open port but a VPN's. The bridge registers with the provider over SIP and keeps that connection open; incoming calls come down it, and the sound starts from our side (symmetric RTP), so an ordinary home router is enough. No STUN, no TURN, no port forwarding. Texts are fetched by asking the provider every 10 to 30 seconds. Webhooks are an option (faster texts, outgoing pictures at Telnyx and Twilio).

| Provider | Calls in | Calls out | Texts in | Texts out |
|---|---|---|---|---|
| Telnyx | yes | yes | by polling its logs: **inferred from its docs, to be tested on a real account** | texts; pictures need a public address |
| Twilio, SIP Domain | yes, with a TwiML Bin | yes | yes | texts; pictures need a public address |
| Twilio, Elastic trunk | needs an open port | yes | yes | texts; pictures need a public address |
| VoIP.ms | yes | yes | yes (home IP on its allow list) | texts and pictures |

If polling Telnyx turns out not to work, the least exposure is one path (`/hook/<secret>/<line>`) on the reverse proxy, with Telnyx's signature checked on every request; never a tunnel that decrypts.

### Lines and people (spec §10.11)
- A line is one number and has **one owner**, who gets its calls and texts. One owner can have several lines.
- An **admin** can let other people at home make calls from a line, with a daily limit in minutes each. They get calls-only chats of their own, and can take calls the owner passes to them. They can't text, read the owner's chats or call log, get calls directly, or let others in. The owner can take someone off; that ends their call at once.
- **Transfer:** at once, or ask first with the caller on hold. Not taken, it returns to the owner, then goes to voicemail. The phone company's side of the call stays as it is; only who is connected at home changes.
- Three calls at once per line by default, one of them kept for calling out. A call that comes while the owner is on another goes to voicemail.
- Who used a line, how long and about what it cost: the owner and admins see that in the apps, without the numbers. The numbers aren't secret from whoever runs the bridge (it has to dial them; its log of calls still to be ended, its state folder and its token's feed can hold them) nor from the phone company, whose bill lists them. The person is told all of that.
- Someone the owner's contact rules hold as a request doesn't ring: their missed call and voicemail wait in the requests.

### Voicemail
After 25 s without an answer, or when the owner declines or is busy, the bridge answers, plays a greeting and records up to 3 minutes. The message is an audio message in the caller's chat. It waits on disk while homewren is down. The bridge records nothing but voicemail.

### Recording a call
Anyone in a call can record it (spec §6.9), a phone call too. homewren does the recording; the bridge plays the person on the phone a short tone at the start and every 15 seconds. If it can't play the tone, the call isn't recorded. With the setting "only the person who started the call", whoever answered an incoming call counts as that person. homewren requires the bridge's confirmation that the tone was sent; it can't know that the person heard it. Many places require telling the other person, and some want more than a tone: say it as well.

### Privacy and safety
- Red lock: the phone company sees and hears everything. Between home and the company, TLS and SRTP are required unless turned off for a line, loudly.
- Emergency numbers are refused in the apps and again in the bridge, with a clear text. 911 through a home server would fail with the power or the internet.
- Daily caps on calls and minutes (out, in and voicemail separately) and texts, written down before they are spent; the owner is told when one is reached. Other countries, Caribbean +1 numbers, 900 and carrier-billed codes, satellite numbers and known paid ranges are off unless allowed.
- **A hangup must reach the phone company**, or the call goes on costing money. The bridge writes each call down before it is connected and repeats the hangup until it is confirmed, over outages and restarts, and whether or not homewren is up. If home loses its internet or power during a call and never comes back, nothing at home can end it: only session timers (RFC 4028, which the bridge asks for; whether each provider honours them is untested) or the provider's own limits do. So: a maximum call length and a spending limit at the provider, and no automatic refill.
- **Session timers never cut a live call.** When a provider doesn't refresh, or refuses the bridge's refresh, the call goes on for as long as audio comes in.
- Robocalls don't block the line's ringing: calls that are only logged have their own limit and queue, and repeated ones from a number are merged.
- A text the server won't take is skipped with a note to the owner, never silently.

### Costs and catches
About $1.10 a month for a number, half a cent to one cent a text and one to two cents a minute (USD, December 2026; table in the README). Banks often refuse codes to VoIP numbers (2026 user reports: BMO, CIBC, RBC, Simplii, MBNA, PC Mastercard failed; TD worked), and a ported number gets relabelled as VoIP. Texting US numbers, from Canadian numbers too, needs A2P 10DLC registration (sole proprietor: $4.50 and $15 once, $2 a month). Receiving doesn't. RCS is business-only through providers.

Other ways not built: Plivo ($0.75 a month, $0.0077 a text), and JMP.chat ($4.99 a month, unlimited texts), whose numbers are XMPP contacts.
