// SPDX-License-Identifier: AGPL-3.0-or-later
//
// usePhone: below Tailwind's md breakpoint (48rem), calls take the whole screen.

import { useSyncExternalStore } from 'react'

const QUERY = '(max-width: 47.99rem)'
const mq = typeof window !== 'undefined' ? window.matchMedia(QUERY) : null
function subscribe(fn: () => void) {
  mq?.addEventListener('change', fn)
  return () => mq?.removeEventListener('change', fn)
}
export function usePhone(): boolean {
  return useSyncExternalStore(subscribe, () => !!mq?.matches)
}
