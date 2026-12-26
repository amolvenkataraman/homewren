# Works without internet

Your server is in your house. When the internet is down, chats, files and calls between the people at home should go on. This guide turns that on. The protocol side is spec §4.1.

What stops without the internet: chats with people on other servers, bridges, and push to phones that aren't on your network. They fail at once with a message and never hold up chats at home.

There are two ways, and you can use both:

| | (a) homewren's own local address | (b) your normal name and certificate, at a local address |
|---|---|---|
| Needs | nothing: no domain, no DNS, no certificate authority | a reverse proxy with a publicly trusted certificate on the home network |
| Setting | `HOMEWREN_LOCAL_LISTEN=:8443` | `HOMEWREN_LOCAL_PROXY=192.168.1.10` |
| Phone app | works by itself once signed in | works by itself once signed in |
| Web app | each browser accepts the certificate once | works by itself, with a DNS record on your router |

Phones read the addresses from the server while they are connected and keep them. So sign in, or open the app, once after turning this on. After that the app picks the address by itself.

## (a) homewren's own local address

```
HOMEWREN_LOCAL_LISTEN=:8443
```

homewren listens there with TLS 1.3, beside its normal address. It makes a certificate and keeps it in `HOMEWREN_DATA_DIR`. At start it logs the addresses, the certificate's SHA-256 and the server's code.

- The certificate is self-signed, and that is safe here: no phone accepts it just because it was offered. Phones check it against the server's key, which they already know or which you compare once. A browser shows a warning, and you compare the fingerprint.
- The certificate names no address. Anyone who can connect can read a certificate, and yours would otherwise tell them where your LAN and VPN are. So the browser's warning may also say that the name is wrong; the fingerprint is what counts. When the machine's addresses change, the certificate stays the same. Still give the server a fixed address in your router (a DHFCP reservation), so that phones find it.
- homewren answers only at the LAN and VPN addresses it hands out, and closes connections to any other address of the machine, such as a public IPv6 address.
- `HOMEWREN_LOCAL_URLS=192.168.1.10,10.8.0.1` names the addresses by hand, instead of the ones homewren finds. Do this when homewren runs in a container. homewren can't see there which address someone connected to, so publish the port on the LAN and VPN addresses only (`192.168.1.10:8443:8443` in Compose, not `8443:8443`).
- `HOMEWREN_LOCAL_CERT` and `HOMEWREN_LOCAL_KEY` use certificate files of your own. The names in them are then up to you. Renew them with the same key (`--reuse-key` in certbot). If the key changes, homewren says so in its log. The phone app checks the server's own key again and goes on by itself, but every browser has to accept the new certificate.
- **Don't forward this port on your router.** It is for the LAN and the VPN. Open it in the server's firewall for those networks only.

**Signing in there for the first time, with no internet.** In the phone app, type `192.168.1.10:8443`. The app shows the server's code: compare it with the one in the server's log, or on a device that is signed in under Account › Works without internet. Or skip the comparing: that same page in the web app shows a pairing code; copy it and paste it as the server address on the phone. The code is also shown as a QR code for the phone's camera. The app then asks before it contacts that server, and you still compare the server's code, because anyone can make such a link. Some camera apps don't open `hfcppair1:` links; pasting always works.

## (b) Your normal certificate at a local address

nginx already answers for `chat.example.org`. Tell homewren where nginx is on your own network:

```
HOMEWREN_PUBLIC_URL=https://chat.example.org
HOMEWREN_LISTEN=127.0.0.1:8080
HOMEWREN_TRUSTED_PROXIES=127.0.0.1
HOMEWREN_TLS_PROXY_CERT=/etc/ssl/example.org/fullchain.pem
HOMEWREN_LOCAL_PROXY=192.168.1.10,10.8.0.1
```

`HOMEWREN_TLS_PROXY_CERT` is the certificate nginx uses (not its key), in a place homewren can read. Without it the phone app shows a red lock on every chat.

`HOMEWREN_LOCAL_PROXY=auto` uses all of this machine's LAN and VPN addresses. The phone app then connects to that IP address and still demands the certificate for `chat.example.org`, so it needs no DNS at all.

**The web app** can't choose an IP address, so it needs DNS: add a record on your router (or Pi-hole, or dnsmasq) that sends `chat.example.org`, and the name the web app itself is served from, to `192.168.1.10`. homewren never serves the web app, so the machine at home has to:

```nginx
server {
    listen 443 ssl;
    server_name app.example.org;                # the web app: static files
    ssl_certificate     /etc/ssl/example.org/fullchain.pem;
    ssl_certificate_key /etc/ssl/example.org/privkey.pem;
    root /srv/chat-web;                         # web/dist
    location / { try_files $uri /index.html; }
}
```

Two things that get in the way of a DNS record:

- **DNS rebinding protection.** Many routers drop answers that point a public name at a private address. Add an exception for your domain (`rebind-domain-ok=/example.org/` in dnsmasq).
- **Private DNS on Android** (Settings › Network & internet), when set to a provider's name, skips your router, and with no internet it resolves nothing. This affects browsers. The Chat app doesn't use DNS for a local address. For browsers at home, set it to Automatic or Off. The same goes for "secure DNS" in a desktop browser.

Certificates run out. A wildcard renewed through DNS-01 needs the internet now and then, but nothing has to reach your server from outside. An outage shorter than the time the certificate has left is no problem. With (a) on as well, there is no such limit.

### Browsers and (a)

Without a DNS record, a browser can use the self-signed address: Account › Works without internet › Set up. It shows the fingerprint to compare, opens the address so you can accept the certificate, and tests it. If you don't compare, Chat shows an amber lock while it uses that address, because a browser doesn't tell the app which certificate it got. Some browsers also ask whether the web app may reach devices on your local network: allow it.

The web app itself has to load too. A browser that has opened it before opens it again without the internet; for any other one, serve it from a machine at home, as above.

## Only a VPN from outside, nothing else forwarded

The server needs no address on the public internet. The router forwards one UDP port, WireGuard's, and that's all. Phones use the LAN at home and the VPN elsewhere. In this example the LAN is `192.168.1.0/24`, the server is `192.168.1.10` on it and `10.8.0.1` on the VPN.

```
HOMEWREN_PUBLIC_URL=https://chat.example.org
HOMEWREN_LISTEN=127.0.0.1:8080
HOMEWREN_TRUSTED_PROXIES=127.0.0.1
HOMEWREN_TLS_PROXY_CERT=/etc/ssl/example.org/fullchain.pem
HOMEWREN_LOCAL_PROXY=192.168.1.10,10.8.0.1
HOMEWREN_LOCAL_LISTEN=:8443
HOMEWREN_MEDIA_IPS=192.168.1.10,10.8.0.1
```

**nginx, listening on the LAN and the VPN only:**

```nginx
map $http_upgrade $connection_upgrade { default upgrade; '' close; }

server {
    listen 192.168.1.10:443 ssl;
    listen 10.8.0.1:443 ssl;                    # no "listen 443": nothing on any other address
    server_name chat.example.org;
    ssl_certificate     /etc/ssl/example.org/fullchain.pem;
    ssl_certificate_key /etc/ssl/example.org/privkey.pem;
    ssl_protocols TLSv1.3;
    client_max_body_size 0;                     # homewren has its own limit

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_read_timeout 1h;                  # the WebSocket
        proxy_buffering off;
        proxy_request_buffering off;
    }
}
```

Every other `server` block in this nginx needs the same two `listen` lines, or it still answers on all addresses. nginx doesn't start while `10.8.0.1` doesn't exist. Start it after the VPN (`systemctl edit nginx`: `[Unit]`, `After=wg-quick@wg0.service`, `Wants=wg-quick@wg0.service`).

**The name.** Set `chat.example.org` to `10.8.0.1` in public DNS, and to `192.168.1.10` on your router. The wildcard certificate keeps working, since DNS-01 never connects to your server. Anyone can look up that private address, but nobody can reach it. If you'd rather not publish it, leave the name out of public DNS and give the phones' VPN a DNS server of your own.

**The first sign-in** happens at home, or on the VPN: with the name, or with `192.168.1.10:8443` and the server's code as in (a).

**Calls.** homewren offers the LAN and VPN addresses from the settings above to calls by itself. `HOMEWREN_MEDIA_IPS` still has to name any address homewren can't see, such as the host's when it runs in a container. Open UDP 7882 and TCP 7881 to the LAN and the VPN in the server's firewall. If a local address has no matching media address, homewren warns at start: "calls won't work at the local address …".

**People on other servers** can't reach a VPN-only server. Federation then works only with servers on the same VPN (`HOMEWREN_FED_URL`), or not at all.

**The lock** stays as it is: a WireGuard server of your own is not a third party. On Tailscale, NetBird or ZeroTier it is amber, because a company coordinates the connection. If your own VPN uses addresses from `100.64.0.0/10`, as Tailscale does, and homewren runs in a container, homewren can't tell the two apart and apps show amber with "an unknown VPN". Set `HOMEWREN_LOCAL_VPN=own` to say that it is yours.

### WireGuard on the phone

Send only the VPN's own addresses through the tunnel, not the LAN's:

```
[Interface]
Address = 10.8.0.2/24
PrivateKey = …

[Peer]
PublicKey = …
Endpoint = vpn.example.org:51820
AllowedIPs = 10.8.0.0/24
PersistentKeepalive = 25
```

Don't add `192.168.1.0/24` or `0.0.0.0/0`. When the internet at home is down, the phone can't reach `vpn.example.org`, and everything routed into the tunnel disappears, including the way to a server two metres away.

**What the app does.** It looks for the LAN address over the Wi-Fi network itself first, and only then through the VPN. Android doesn't always allow that:

- An app may go around a VPN only if the VPN allows it, and WireGuard's app doesn't ask for that. The attempt is refused (`EPERM`), and Chat says that the VPN is in the way.
- With the `AllowedIPs` above, the LAN isn't part of the tunnel, so it follows the phone's normal network. While that is the Wi-Fi, everything works with the VPN on.
- When the Wi-Fi has no internet, Android may make mobile data the normal network. The LAN is then out of reach with the VPN on. Any of these fixes it: turn the VPN off while you're at home, tell Android to stay on the Wi-Fi when it asks about a network without internet, or turn mobile data off.
- Or leave Chat out of the tunnel for good (in the tunnel's settings in WireGuard, under its list of applications). It then works at home at any time, but not away from home.
- **"Always-on VPN" with "Block connections without VPN"** (Settings › Network & internet › VPN) blocks everything outside the tunnel, the LAN included. With that on, Chat can't work at home while the internet is down. Always-on without blocking follows the points above.

### Moving between the LAN and the VPN

- **Messages** are safe. The app connects again at the other address, goes on after the last event it had, and repeats what wasn't answered with the same transaction number, so nothing is lost or doubled.
- **A call** keeps going if the media finds a way through on the new network: homewren offers the LAN and VPN addresses from the start. Expect some seconds of silence. If it finds none, the call ends with a message; call again.

## After a power cut: the wrong time

A small server without a battery clock (a Raspberry Pi) starts with an old date after a power cut, and with no internet nothing corrects it. Chats, files, calls and signing in work anyway: nobody's session ends by the clock, and the current apps check the server without comparing clocks.

- New messages carry the wrong date until the clock is right again. Their order is correct, because the server numbers them. A chat with such messages can sit lower in the list than it should.
- When the clock jumps to the right time, links to pictures and files made before that run out. Apps get new ones when they load the chat again.
- With (b), the phone or browser checks the certificate's dates against its own clock, so the server's doesn't matter.
- What has an end time by the server's clock (a status "until 5 pm", say) ends too late.

A clock module with a battery costs little and avoids all of it.

## Try it before you need it

1. Open the app at home, then Account › Works without internet. The addresses should be listed.
2. Unplug the router's internet cable, not the Wi-Fi.
3. Send a message between two phones and make a call. The lock sheet says "Connected directly to" and the address.
4. Do it once more with the VPN on.
