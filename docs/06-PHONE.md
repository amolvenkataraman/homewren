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

## 2. Provider numbers
Port or rent a North American number at Telnyx, Twilio, Plivo or VoIP.ms; texts and calls arrive by webhook and SIP. No hardware, but you pay per text.

| Provider | Number / month (USD) | Per SMS | Notes |
|---|---|---|---|
| Telnyx | from $1.00 | not confirmed | Clean MMS; numbers attach to SIP easily |
| Twilio | $1.15 | $0.0083 + carrier fees | Short-code reception needs a support ticket |
| Plivo | $0.75 | $0.0077 | |
| VoIP.ms | from $1.10 | $0.0075 | Canadian, good SIP; MMS API weak; 100 sends/day by default |
| JMP.chat | $4.99 (unlimited texts) | included | Numbers as XMPP contacts; can be a backend via XMPP |

Caveats: banks often refuse codes to VoIP numbers (2026 user reports: BMO, CIBC, RBC, Simplii, MBNA, PC Mastercard failed; TD worked), and a ported number gets relabelled as VoIP. Texting Canadians from a number bought after 26 March 2025 needs a one-time verification; texting US numbers needs A2P 10DLC registration (sole-proprietor route: $4.50 + $15 once, $2/month). Receiving needs neither. RCS is business-only through providers.
