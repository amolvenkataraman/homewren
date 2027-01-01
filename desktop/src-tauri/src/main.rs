// SPDX-License-Identifier: AGPL-3.0-or-later
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use serde::Serialize;

#[derive(Serialize)]
struct ClipboardImage {
    width: usize,
    height: usize,
    rgba: Vec<u8>,
}

/// Reads an image directly from the OS clipboard (works around WebKitGTK's
/// missing image paste events on Linux, and also works on Windows/macOS).
#[tauri::command]
fn read_clipboard_image() -> Option<ClipboardImage> {
    let mut cb = arboard::Clipboard::new().ok()?;
    let img = cb.get_image().ok()?;
    Some(ClipboardImage {
        width: img.width,
        height: img.height,
        rgba: img.bytes.into_owned(),
    })
}

fn main() {
    tauri::Builder::default()
        .invoke_handler(tauri::generate_handler![read_clipboard_image])
        .run(tauri::generate_context!())
        .expect("error while running Homewren desktop");
}
