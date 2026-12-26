// SPDX-License-Identifier: AGPL-3.0-or-later
//
// knowndevice.ts: proof that this browser signed in before, for the sign-in page.

// This browser signed in here before (spec §5.3): a hash of the last session's
// token, kept after signing out. It opens nothing; it only tells the server
// that other people's wrong passwords shouldn't make this browser wait.
const deviceKey = (origin: string, user: string) => `homewren.known:${origin}:${user.split('@')[0]}`

export async function rememberDevice(origin: string, user: string, token: string) {
  try {
    const h = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(token))
    localStorage.setItem(deviceKey(origin, user), [...new Uint8Array(h)].map((b) => b.toString(16).padStart(2, '0')).join(''))
  } catch {
    // no storage, or a plain-HTTP test page: signing in works without it
  }
}
export function knownDevice(origin: string, user: string): string {
  try {
    return localStorage.getItem(deviceKey(origin, user)) || ''
  } catch {
    return ''
  }
}
