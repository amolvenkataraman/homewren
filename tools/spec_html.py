#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Render spec/PROTOCOL-v0.1.md into a standalone HTML page (the published spec artifact).

Usage: python3 tools/spec_html.py spec/PROTOCOL-v0.1.md out/index.html
Needs the `markdown` package (pip install --user markdown).
"""
import re
import sys

import markdown

src, out = sys.argv[1], sys.argv[2]
md = open(src, encoding="utf-8").read()

# Split off the H1 and status paragraph; they go in the hero.
title = re.search(r"^# (.+)$", md, re.M).group(1)
md = re.sub(r"^# .+\n", "", md, count=1, flags=re.M)
status, _, rest = md.partition("\n## ")
rest = "## " + rest

conv = markdown.Markdown(extensions=["tables", "fenced_code", "toc", "sane_lists"],
                         extension_configs={"toc": {"toc_depth": "2"}})
body = conv.convert(rest)
status_html = markdown.markdown(status.strip())

# Wrap tables and code blocks so they scroll on their own; add Copy buttons to code.
body = re.sub(r"<table>", '<div class="scroll"><table>', body).replace("</table>", "</table></div>")
body = re.sub(r"<pre>", '<div class="code"><button type="button" class="copy">Copy</button><pre>', body).replace("</pre>", "</pre></div>")

def short(name):
    return re.sub(r"^[0-9]+\. ", "", name)


nav = "".join('<a href="#%s">%s</a>' % (t["id"], short(t["name"]))
              for t in conv.toc_tokens if t["level"] == 2)

PAGE = """<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>HFCP protocol v0.1</title>
<meta name="claude:search" content="The draft specification of a household chat protocol: identifiers, optional server domain, per-conversation federation states, objects, HTTP and WebSocket endpoints, event sync and error codes. A long technical reference page with a section bar, tables and copyable JSON examples, opening with a diagram of the off, on and locked federation states. Similar to an RFC or API reference.">
<link rel="preconnect" href="https://fonts.googleapis.com">
<link href="https://fonts.googleapis.com/css2?family=Space+Grotesk:wght@500;700&family=Inter:wght@400;600&family=JetBrains+Mono:wght@400&display=swap" rel="stylesheet">
<style>
:root{color-scheme:light dark;--bg:light-dark(#fff,#000);--ink:light-dark(#0b0b0b,#f2f2f2);--mute:light-dark(#555,#a8a8a8);--line:light-dark(#e3e3e3,#262626);--soft:light-dark(#f4f4f4,#121212);--mint:#b8f5d0;--field:light-dark(#b8f5d0,#000);--fink:light-dark(#0b0b0b,#b8f5d0)}
:root[data-theme=light]{color-scheme:light}:root[data-theme=dark]{color-scheme:dark}
*{box-sizing:border-box;min-width:0}
html{scroll-padding-top:72px}
body{margin:0;background:var(--bg);color:var(--ink);font:16px/1.6 Inter,system-ui,sans-serif;overflow-x:clip}
h1,h2,h3{font-family:"Space Grotesk",Inter,sans-serif;line-height:1.1}
h1{font-size:clamp(36px,6vw,56px);margin:0 0 .3em}
h2{font-size:clamp(24px,3vw,32px);margin:2.2em 0 .6em;padding-top:.6em;border-top:2px solid var(--ink)}
h3{font-size:19px;margin:1.6em 0 .4em}
p,li{max-width:72ch}
a{color:inherit}
code{font:14px/1.5 "JetBrains Mono",ui-monospace,monospace;background:var(--soft);padding:1px 4px;border-radius:3px;overflow-wrap:anywhere}
pre{margin:0;padding:16px;overflow-x:auto;background:var(--soft);border-radius:8px}
pre code{background:none;padding:0;overflow-wrap:normal;white-space:pre}
.code{position:relative;margin:1em 0}
.copy{position:absolute;top:8px;right:8px;font:600 13px Inter,sans-serif;min-height:32px;padding:0 12px;border-radius:6px;border:1px solid var(--line);background:var(--bg);color:var(--ink);cursor:pointer}
.scroll{overflow-x:auto;margin:1em 0}
table{border-collapse:collapse;width:100%;font-size:15px}
th,td{text-align:left;vertical-align:top;padding:8px 12px 8px 0;border-bottom:1px solid var(--line)}
th{font-weight:600;border-bottom:2px solid var(--ink)}
td code{white-space:nowrap}
.hero{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,440px),1fr))}
.hero>div{padding:clamp(28px,5vw,64px) max(5vw,16px)}
.field{background:var(--field);color:var(--fink)}
.field p{font-size:17px}
.facts{list-style:none;padding:0;margin:1.4em 0 0;display:grid;gap:10px}
.facts li{padding-left:14px;border-left:3px solid currentColor}
.states{display:grid;gap:14px}
.st{display:grid;grid-template-columns:7em minmax(0,1fr);gap:4px 16px;align-items:center;padding:16px;border:2px solid var(--ink);border-radius:10px}
.st b{font:700 26px "Space Grotesk",sans-serif}
.st span{color:var(--mute);font-size:15px}
.st code{font-size:15px}
.st.on{background:var(--mint);color:#0b0b0b;border-color:#0b0b0b}
.st.on span{color:#24452f}
.arrow{font-size:15px;color:var(--mute);padding-left:16px}
.arrow strong{color:var(--ink)}
nav.scroll{display:flex;gap:6px 22px;white-space:nowrap;padding:12px max(5vw,16px);border-block:1px solid var(--line);font-size:15px;margin:0;background:var(--bg)}
@media(min-width:900px){nav.scroll{position:sticky;top:0;z-index:2}}
nav a{text-decoration:none}nav a:hover{text-decoration:underline}
main{max-width:1000px;margin:0 auto;padding:8px max(5vw,16px) 64px}
main>h2:first-child{border-top:0;margin-top:1em}
:focus-visible{outline:3px solid light-dark(#0a7a45,#b8f5d0);outline-offset:2px}
footer{font-size:13px;color:var(--mute);border-top:1px solid var(--line);margin-top:48px;padding-top:16px}
</style>
</head>
<body>
<header class="hero">
  <div class="field">
    <h1>__TITLE__</h1>
    __STATUS__
    <ul class="facts">
      <li>One server is the truth; phones and laptops are views onto it.</li>
      <li>One transport: HTTPS plus one WebSocket, JSON. Encrypted or refused.</li>
      <li>Servers are API-only; clients live anywhere, like mail clients.</li>
      <li>One sync primitive: give me everything after <code>seq</code> N.</li>
      <li>No domain needed. Federation is opened per conversation, one way.</li>
    </ul>
  </div>
  <div>
    <h3 style="margin-top:0">Every conversation starts local only</h3>
    <div class="states">
      <div class="st"><b>off</b><span>Default. Members are <code>alice</code>, <code>bob</code>. Remote people can't be added.</span></div>
      <div class="arrow">↓ owner opens it (needs a server domain) · <strong>no way back</strong></div>
      <div class="st on"><b>on</b><span>Paired servers can join. Members are <code>alice@home.example</code>.</span></div>
      <div class="arrow">↓ lock &nbsp;·&nbsp; ↑ reopen</div>
      <div class="st"><b>locked</b><span>Local only again, remote members removed. Addresses keep the domain.</span></div>
    </div>
  </div>
</header>
<nav class="scroll">__NAV__</nav>
<main>
__BODY__
<footer>Rendered from <code>spec/PROTOCOL-v0.1.md</code>. Prose CC BY 4.0; schemas MIT. Working name "HFCP".</footer>
</main>
<script>
{
for (const b of document.querySelectorAll('.copy')) {
  b.addEventListener('click', async () => {
    const text = b.nextElementSibling.textContent;
    try { await navigator.clipboard.writeText(text); b.textContent = 'Copied'; }
    catch (e) { b.textContent = 'Copy blocked'; }
    setTimeout(() => { b.textContent = 'Copy'; }, 1500);
  });
}
}
</script>
</body>
</html>
"""
html = (PAGE.replace("__TITLE__", title).replace("__STATUS__", status_html)
        .replace("__NAV__", nav).replace("__BODY__", body))
open(out, "w", encoding="utf-8").write(html)
print(f"wrote {out} ({len(html)} bytes)")
