// SPDX-License-Identifier: AGPL-3.0-or-later
//
// quality.ts: how well each device in a call is connected, as the server
// measures it (spec §6.9, "Weak connections").

/** 3 good, 2 fair, 1 poor. */
export type Level = 1 | 2 | 3

export type Quality = {
  /** Ours; undefined while the server doesn't know (yet). */
  you?: Level
  /** Everyone's, by device. */
  people: Record<string, Level>
  /** The mids of pictures our link has no room for now. */
  paused: string[]
}

const level = (v: unknown): Level | undefined => (v === 1 || v === 2 || v === 3 ? v : undefined)

/** A call.quality frame, as far as it makes sense. */
export function readQuality(f: { you?: { level?: unknown }; people?: unknown; paused?: unknown }): Quality {
  const people: Record<string, Level> = {}
  if (Array.isArray(f.people))
    for (const p of f.people) {
      const l = level(p?.level)
      if (l && typeof p.device === 'string') people[p.device] = l
    }
  return { you: level(f.you?.level), people, paused: Array.isArray(f.paused) ? f.paused.filter((x) => typeof x === 'string') : [] }
}

export function qualityText(l: Level, whose = ''): string {
  const what = { 3: 'Good connection', 2: 'Fair connection', 1: 'Weak connection' }[l]
  return whose ? `${whose}: ${what.toLowerCase()}` : what
}

/** How to send the small copy of the camera (§6.9 call.small): a quarter of the size, few pictures a second. */
export function smallEncoding(kbps: number): { scaleResolutionDownBy: number; maxBitrate: number; maxFramerate: number } {
  return { scaleResolutionDownBy: 4, maxBitrate: Math.max(30, Math.min(300, kbps)) * 1000, maxFramerate: 15 }
}
