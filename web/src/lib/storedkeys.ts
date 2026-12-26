// SPDX-License-Identifier: AGPL-3.0-or-later
//
// storedkeys.ts: everything this app keeps in the browser is under
// `homewren.`. Earlier versions used `hcp.`: what they saved moves over once,
// so people stay signed in and unsent texts still go out. main.tsx imports
// this before anything that reads a key.

type Store = Pick<Storage, 'length' | 'key' | 'getItem' | 'setItem' | 'removeItem'>

const OLD = 'hcp.'
const NEW = 'homewren.'
/** Not moved: notify.ts removes it. */
const LEAVE = 'hcp.pushPrompt'

/** Moves the old keys to their new names. A value already under the new name is newer, and wins. */
export function moveOldKeys(st: Store) {
  const old: string[] = []
  for (let i = 0; i < st.length; i++) {
    const k = st.key(i)
    if (k?.startsWith(OLD) && k !== LEAVE) old.push(k)
  }
  for (const k of old) {
    const to = NEW + k.slice(OLD.length)
    const v = st.getItem(k)
    try {
      if (v !== null && st.getItem(to) === null) st.setItem(to, k === OLD + 'session' ? convertSession(v) : v)
      st.removeItem(k)
    } catch {
      // Storage is full: the old key stays, for the next start.
    }
  }
}

/** The session holds the server's discovery document, whose version key was `hcp`. */
function convertSession(v: string): string {
  try {
    const s = JSON.parse(v)
    if (typeof s?.disc?.hcp !== 'string') return v
    const { hcp, ...rest } = s.disc
    return JSON.stringify({ ...s, disc: { hfcp: hcp, ...rest } })
  } catch {
    return v
  }
}

for (const area of ['localStorage', 'sessionStorage'] as const) {
  try {
    const st = globalThis[area]
    if (st) moveOldKeys(st)
  } catch {
    // no storage
  }
}
