// SPDX-License-Identifier: AGPL-3.0-or-later
//
// layout.ts: chat display style preference ('bubbles' | 'discord'), stored locally.

import { useSyncExternalStore } from 'react'

export type ChatLayout = 'bubbles' | 'discord'

const KEY = 'homewren.layout'
const listeners = new Set<() => void>()

let current: ChatLayout = readInitial()

function readInitial(): ChatLayout {
  try {
    return localStorage.getItem(KEY) === 'discord' ? 'discord' : 'bubbles'
  } catch {
    return 'bubbles'
  }
}

export function getLayout(): ChatLayout {
  return current
}

export function setLayout(next: ChatLayout) {
  if (current === next) return
  current = next
  try {
    localStorage.setItem(KEY, next)
  } catch {
    // Private browsing or full storage.
  }
  for (const fn of listeners) fn()
}

export function useLayout(): ChatLayout {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
    getLayout,
    getLayout,
  )
}
