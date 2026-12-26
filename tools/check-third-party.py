#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Fail if anything we ship could contact a third party (spec §1, principle 10).

A secure channel, not a wiretap: a client talks to its own server and the media
server that server names, and nothing else. This scans built artifacts (the web
client's dist/, the Android APK, the server's Go sources) for hard-coded hosts
of the kinds that would break that: public STUN/TURN servers, vendor push
services, analytics, crash reporting, CDNs and hosted fonts.

    tools/check-third-party.py web/dist android/app/build/outputs/apk/release/*.apk internal cmd

Strings that a library merely mentions (licence URLs, doc links) aren't
connections; only the patterns below fail the check. When a new library adds
one, find out whether it is ever contacted (and override it, as with
livekit-android's STUN fallback) before allowlisting it in ALLOWED with a reason.
"""
import os
import re
import sys
import zipfile

# Hosts that would mean a connection to a third party.
FORBIDDEN = re.compile(
    rb"(?:stuns?|turns?):(?!localhost|127\.|\[)[a-z0-9.-]+\.[a-z]{2,}"  # any public STUN/TURN server
    rb"|[a-z0-9.-]*(?:"
    rb"fcm\.googleapis\.com|android\.googleapis\.com|firebase[a-z0-9.-]*|firebaseio\.com|app-measurement\.com"
    rb"|google-analytics\.com|googletagmanager\.com|doubleclick\.net|crashlytics\.com"
    rb"|fonts\.googleapis\.com|fonts\.gstatic\.com|ajax\.googleapis\.com"
    rb"|push\.services\.mozilla\.com|push\.apple\.com|notify\.windows\.com"
    rb"|sentry\.io|bugsnag\.com|segment\.(?:io|com)|mixpanel\.com|amplitude\.com|posthog\.com|datadoghq\.com|newrelic\.com"
    rb"|cdn\.jsdelivr\.net|unpkg\.com|cdnjs\.cloudflare\.com"
    rb"|cloud-api\.livekit\.io|livekit\.cloud"
    rb"|tailscale\.com|ts\.net"
    rb")"
)

# Matches that were checked and are never contacted, with the reason.
ALLOWED = {
    # livekit-client only calls its region API for *.livekit.cloud URLs; a
    # self-hosted media server never matches. Kept in the bundle, never used.
    b"cloud-api.livekit.io": "livekit-client region lookup, only for LiveKit Cloud URLs",
    # livekit-client (web) and livekit-android: the checks that recognise LiveKit Cloud URLs. livekit-android
    # (room/RegionUrlProvider.kt, 2.32.0) only asks for regions when the URL the app connects to itself ends in
    # .livekit.cloud or .livekit.run (isLKCloud), and then asks that same host; our media URL comes from our own
    # server and the app's host allowlist refuses any other host anyway.
    b"livekit.cloud": "livekit-client and livekit-android: the check that recognises LiveKit Cloud URLs",
    # Test fixtures that prove vendor endpoints are refused.
    b"fcm.googleapis.com": "Go tests only: proves the server refuses vendor push endpoints",
    b"updates.push.services.mozilla.com": "Go tests only: proves the server refuses vendor push endpoints",
    b"web.push.apple.com": "Go tests only: proves the server refuses vendor push endpoints",
    b"wns2-by3p.notify.windows.com": "Go tests only: proves the server refuses vendor push endpoints",
    b"push.apple.com": "internal/push: the vendor denylist itself",
    b"notify.windows.com": "Go tests only",
}
# ALLOWED entries that apply only in some files (the rest must never appear in shipped code).
ONLY_IN = {
    b"fcm.googleapis.com": ("_test.go",),
    b"updates.push.services.mozilla.com": ("_test.go",),
    b"web.push.apple.com": ("_test.go",),
    b"wns2-by3p.notify.windows.com": ("_test.go",),
    b"push.apple.com": ("_test.go",),
    b"notify.windows.com": ("_test.go",),
}

# Files that list vendor hosts in order to refuse them.
DENYLISTS = ("internal/push/hosts.go", "tools/check-third-party.py")

EXT = (".js", ".mjs", ".html", ".css", ".json", ".go", ".kt", ".kts", ".xml", ".yaml", ".yml", ".apk", ".aar", ".jar")

# The refusal list itself (spec §5.4). Clients bundle a copy under this file name (the Android app as the Java
# resource hfcp/third-party-hosts.json), so inside a file of that name the list's own entries are not findings;
# anything else there, and every entry anywhere else, still is.
#
# The web client compiles the list into its JS bundle instead (web/src/lib/thirdparty.ts). There a list entry is
# skipped only when it is a whole string literal ("host", 'host' or `host`, also inside an escaped JSON string)
# in a file that also carries the list's version string. The same host inside a URL or any longer string, or in
# a file without the list, still fails.
#
# Only refuse-category hosts fail. A host whose most specific list entry is in a warn category (tunnels, app
# hosting, cloud: allowed, shown to people) is not a finding. stun:/turn: URLs always fail: v0.1 uses none (§6.9).
EMBEDDED_LIST = "third-party-hosts.json"


def load_list():
    import json
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "spec", EMBEDDED_LIST)
    with open(path, "rb") as f:
        data = json.load(f)
    entries = {h.lower().rstrip(".").encode() for entries in data["hosts"].values() for h in entries}
    actions = {}
    for cat, hosts in data["hosts"].items():
        c = data["categories"][cat]
        action = c.get("action", "refuse") if isinstance(c, dict) else "refuse"
        for h in hosts:
            actions[h.lower().rstrip(".").encode()] = action
    return entries, data["version"].encode(), actions


LIST_ENTRIES, LIST_VERSION, LIST_ACTIONS = load_list()


def list_action(host):
    """The action of host's most specific list entry ("refuse", "warn"), or None if unlisted."""
    h = host
    while h:
        if h in LIST_ACTIONS:
            return LIST_ACTIONS[h]
        if b"." not in h:
            return None
        h = h.split(b".", 1)[1]
    return None


def quoted_entry(data, start, end, host):
    """data[start:end] is host, a list entry, standing alone as a string literal."""
    if host not in LIST_ENTRIES or start < 1:
        return False
    q = data[start - 1:start]
    if q not in (b'"', b"'", b"`"):
        return False
    after = data[end:end + 1]
    if after == b"\\" and q == b'"' and data[start - 2:start - 1] == b"\\":
        after = data[end + 1:end + 2]  # \"host\" inside a JSON.parse("...") string
    return after == q


def scan_bytes(data, where, out):
    if where.endswith(DENYLISTS):
        return
    low = data.lower()
    bundled = LIST_VERSION in data  # a JS bundle that compiled the list in
    for m in FORBIDDEN.finditer(low):
        host = m.group(0).lstrip(b".")
        if where.endswith(EMBEDDED_LIST) and host in LIST_ENTRIES:
            continue
        if bundled and quoted_entry(low, m.end() - len(host), m.end(), host):
            continue
        if not re.match(rb"(?:stuns?|turns?):", host) and list_action(host) == "warn":
            continue  # allowed, shown to people as a warning (spec §5.4)
        if host in ALLOWED and (host not in ONLY_IN or any(s in where for s in ONLY_IN[host])):
            continue
        out.append((host.decode(errors="replace"), where))


def scan_file(path, out):
    if path.endswith((".apk", ".aar", ".jar")):
        with zipfile.ZipFile(path) as z:
            for n in z.namelist():
                if n.endswith((".dex", ".so", ".class", ".xml", ".json", ".properties", ".js", ".html")):
                    scan_bytes(z.read(n), f"{path}!{n}", out)
        return
    with open(path, "rb") as f:
        scan_bytes(f.read(), path, out)


def main(roots):
    if not roots:
        print(__doc__)
        return 2
    out = []
    for root in roots:
        if os.path.isfile(root):
            scan_file(root, out)
            continue
        if not os.path.isdir(root):
            print(f"missing: {root}")
            return 2
        for d, dirs, files in os.walk(root):
            dirs[:] = [x for x in dirs if x not in (".git", ".gradle", "node_modules")]
            for fn in files:
                if fn.endswith(EXT):
                    scan_file(os.path.join(d, fn), out)
    if out:
        print("Third-party hosts found (spec §1, principle 10):")
        for host, where in sorted(set(out)):
            print(f"  {host}  in {where}")
        return 1
    print("ok: no third-party hosts in " + ", ".join(roots))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
