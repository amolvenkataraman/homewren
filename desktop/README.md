# Homewren Desktop (Tauri v2)

Lightweight native desktop wrapper around [`../web/dist`](../web) (~10–15 MB release binary, uses the OS WebView instead of bundling Chromium).

## Keeping disk & RAM usage small

This folder includes [`.cargo/config.toml`](.cargo/config.toml) and release profile settings in [`src-tauri/Cargo.toml`](src-tauri/Cargo.toml) specifically tuned to prevent multi-GB `target/` bloat:

- `incremental = false` and `debug = 0` (eliminates the biggest source of 4–8 GB `target/` directories)
- `opt-level = "s"`, `lto = "thin"`, `strip = true`, `panic = "abort"` (small final binary without fat-LTO RAM spikes)
- `jobs = 2` (keeps laptop CPU/RAM cool during builds)

## Build Prerequisites

- **Linux (Debian/Ubuntu):**
  ```bash
  sudo apt install libwebkit2gtk-4.1-dev libgtk-3-dev libayatana-appindicator3-dev librsvg2-dev patchelf
  ```
- **Windows / macOS:** Only Rust (`rustup`) and Node 22+ are needed (WebView2 / WKWebView are built in).

## Building

```bash
cd desktop/src-tauri
cargo install tauri-cli --locked   # once
cargo tauri build                  # produces ~10-15 MB binary in target/release/
```

To reclaim intermediate build artifacts after copying the final binary:
```bash
cargo clean
```
