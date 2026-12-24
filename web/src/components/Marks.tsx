// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Marks.tsx: how the chat marks look (lib/marks.ts decides where they go).
//  - NetGlyph: a small glyph per network, drawn for this app on a 16×16
//    grid (not the networks' logos), and a generic one for the rest.
//  - NetBadge: a neutral disc carrying a glyph or a count, ringed in the
//    surface behind it. No hue: the disc is white in light, slate in dark.
//  - MarkedAvatar: an Avatar with a badge at its lower right corner (its
//    upper right when a bridged person's presence takes the lower right).
// Badges are decorative (aria-hidden); the same fact is always in text next
// to them: the subtitle, the list preview's prefix, the member's line, the
// name over their messages, or the send button's name.

import type { ReactNode } from 'react'
import { networkLabel } from '../lib/features'
import { glyphFor, type AvatarMark, type Glyph } from '../lib/marks'
import { stateText, type Presence } from '../lib/presence'
import { Avatar, Icon } from './ui'

const circle = (x: number, y: number, r: number) => `M${x - r} ${y}a${r} ${r} 0 1 0 ${2 * r} 0a${r} ${r} 0 1 0 ${-2 * r} 0`
// A round speech bubble with its tail at the lower left.
const roundBubble = 'M2.5 13.5l.9-2.9A5.6 5.6 0 1 1 5.5 12.6z'

const GLYPH_PATHS: Record<Glyph, { d: string; dash?: string }> = {
  // Out of the box: somewhere else.
  generic: { d: 'M9 2.5h4.5V7M13.5 2.5 7.8 8.2M11.5 9.8v3.7h-9v-9h3.7' },
  // Two servers joined, as in the boards (federation; an X would read as "close").
  xmpp: { d: circle(3.6, 8, 2.3) + circle(12.4, 8, 2.3) + 'M5.9 8h4.2' },
  // Square brackets round a small m.
  matrix: { d: 'M5 2.5H3v11h2M11 2.5h2v11h-2M6.2 10.4V6.6M6.2 7.6c0-1.3 1.8-1.3 1.8 0v2.8M8 7.6c0-1.3 1.8-1.3 1.8 0v2.8' },
  whatsapp: { d: roundBubble },
  // The same bubble, dashed.
  signal: { d: roundBubble, dash: '2.2 1.6' },
  // A small game-pad face.
  discord: { d: 'M4.5 4c1.2-.6 2.3-.9 3.5-.9s2.3.3 3.5.9c1.3 2 2 4.2 2 6.6-1 .9-2 1.4-3.2 1.7l-.8-1.3h-3l-.8 1.3c-1.2-.3-2.2-.8-3.2-1.7 0-2.4.7-4.6 2-6.6zM6.2 8.4h.01M9.8 8.4h.01' },
  // A paper plane.
  telegram: { d: 'M14 2.5 1.8 7.4l4.6 1.8 1.8 4.8zM6.4 9.2 14 2.5' },
  // A text bubble with three dots.
  sms: { d: 'M3 3h10a1 1 0 0 1 1 1v6.5a1 1 0 0 1-1 1H7l-3 2.5v-2.5H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM5.5 7.3h.01M8 7.3h.01M10.5 7.3h.01' },
  email: { d: 'M2 3.5h12v9H2zM2.5 4 8 8.5 13.5 4' },
  // A handset.
  tel: { d: 'M3.6 2.6h2.2l1.2 3-1.5 1a7 7 0 0 0 3.9 3.9l1-1.5 3 1.2v2.2a1 1 0 0 1-1.1 1A10.8 10.8 0 0 1 2.6 3.7a1 1 0 0 1 1-1.1z' },
  irc: { d: 'M6.3 2.5 5 13.5M11 2.5l-1.3 11M3 6h10.5M2.5 10H13' },
  // Four bars turning.
  slack: { d: 'M6.5 2.5v5M9.5 8.5v5M2.5 9.5h5M8.5 6.5h5' },
}

export function NetGlyph({ glyph, className = 'size-3' }: { glyph: Glyph; className?: string }) {
  const g = GLYPH_PATHS[glyph] || GLYPH_PATHS.generic
  return (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" strokeDasharray={g.dash} className={className} aria-hidden="true">
      <path d={g.d} />
    </svg>
  )
}

/** Where a badge sits and how big it is, by the size of what it's on. */
const BADGE = {
  sm: { disc: 'size-[17px] -bottom-[3px] -right-[3px]', glyph: 'size-[11px]', count: 'text-[9px]' },
  md: { disc: 'size-[21px] -bottom-[3px] -right-[3px]', glyph: 'size-[13px]', count: 'text-[10px]' },
  lg: { disc: 'size-6 -bottom-0.5 -right-0.5', glyph: 'size-[15px]', count: 'text-xs' },
  // The send button's upper right corner.
  send: { disc: 'size-[18px] -right-1 -top-1', glyph: 'size-[11px]', count: 'text-[9px]' },
  // An avatar's upper right, a little smaller, when presence has the lower right.
  smTop: { disc: 'size-[15px] -top-[3px] -right-[3px]', glyph: 'size-[9px]', count: 'text-[8px]' },
  mdTop: { disc: 'size-[18px] -top-[3px] -right-[3px]', glyph: 'size-[11px]', count: 'text-[9px]' },
  lgTop: { disc: 'size-[21px] -top-0.5 -right-0.5', glyph: 'size-[13px]', count: 'text-[10px]' },
} as const
export type BadgeSize = keyof typeof BADGE
const TOP = { sm: 'smTop', md: 'mdTop', lg: 'lgTop' } as const

/** A badge's tooltip: "On XMPP", "2 people on other networks". */
export function badgeTitle(mark: NonNullable<AvatarMark>): string {
  if (mark.kind === 'count') return mark.n === 1 ? '1 person on another network' : `${mark.n} people on other networks`
  if (mark.kind === 'bot') return 'Bot'
  const label = networkLabel(mark.net)
  return `On ${label === 'Another network' ? 'another network' : label}`
}

/**
 * A neutral disc with a network glyph or a count. `ring` is a border colour
 * class matching the surface behind it, so the disc reads as cut out.
 */
export function NetBadge({ mark, size, ring }: { mark: NonNullable<AvatarMark> | { kind: 'glyph'; glyph: Glyph }; size: BadgeSize; ring: string }) {
  const b = BADGE[size]
  let inner: ReactNode
  let title: string | undefined
  if (mark.kind === 'count') {
    inner = <span className={`${b.count} font-bold leading-none tabular-nums`}>{mark.n > 9 ? '9+' : mark.n}</span>
    title = badgeTitle(mark)
  } else if (mark.kind === 'net') {
    inner = <NetGlyph glyph={glyphFor(mark.net)} className={b.glyph} />
    title = badgeTitle(mark)
  } else if (mark.kind === 'bot') {
    inner = <Icon name="bot" className={b.glyph} />
    title = badgeTitle(mark)
  } else inner = <NetGlyph glyph={mark.glyph} className={b.glyph} />
  return (
    <span aria-hidden="true" title={title} className={`absolute ${b.disc} inline-flex items-center justify-center rounded-full border-2 bg-badge text-fg ${ring}`}>
      {inner}
    </span>
  )
}

// ---------------------------------------------------------------------------
// Presence (spec §6.12): a small shape at the avatar's lower right, on a
// cut-out of the surface behind it. Shape and colour both say the state, so
// it reads without colour too, and none of the colours is a lock's (dark
// green, green, yellow, amber, red): blue for online (a phone for online on
// a phone), violet crescent for away, a foreground disc with a bar for do not
// disturb, a hollow grey ring for offline. Nothing for people without
// presence. Decorative: the avatar's row carries the words ("Bob, away").

export type ShownPresence = Presence & { invisible?: boolean }

/** 16×16 shapes. Holes are even-odd cut-outs, so the surface shows through. */
const PRESENCE_SHAPES = {
  online: { d: 'M2 8a6 6 0 1 0 12 0a6 6 0 1 0 -12 0z', cls: 'text-pres-online' },
  // A crescent: the outer circle less a circle at its upper left.
  idle: { d: 'M8.051 2A6 6 0 1 1 2 8.051A4.4 4.4 0 0 0 8.051 2z', cls: 'text-pres-idle' },
  // A disc with a bar through it (a minus).
  dnd: { d: 'M2 8a6 6 0 1 0 12 0a6 6 0 1 0 -12 0zM4.6 6.7h6.8a1.3 1.3 0 0 1 0 2.6H4.6a1.3 1.3 0 0 1 0-2.6z', cls: 'text-pres-dnd' },
  // A portrait phone with its screen cut out.
  mobile: { d: 'M5.9 1.2h4.2a1.7 1.7 0 0 1 1.7 1.7v10.2a1.7 1.7 0 0 1-1.7 1.7H5.9a1.7 1.7 0 0 1-1.7-1.7V2.9a1.7 1.7 0 0 1 1.7-1.7zM5.9 3.1v8.1h4.2V3.1z', cls: 'text-pres-online' },
} as const

/** The shapes' box, trimmed to the 12-unit disc so it fills the cut-out. */
const VIEW = '1.25 1.25 13.5 13.5'

/** Where the indicator sits and how big it is, by avatar size. */
const PRES = {
  sm: 'size-[14px] -bottom-[2px] -right-[2px] border-2',
  md: 'size-[17px] -bottom-[1px] -right-[1px] border-[3px]',
  lg: 'size-[22px] bottom-0 right-0 border-[3px]',
} as const

/** The surface behind the indicator, as background and border classes matching RING. */
export const SURFACE = {
  bg: 'bg-bg border-bg',
  panel: 'bg-panel border-panel',
  rail: 'bg-rail border-rail',
  list: 'bg-rail border-rail group-hover/row:bg-raised group-hover/row:border-raised group-aria-[current=page]/row:bg-accent-soft group-aria-[current=page]/row:border-accent-soft',
} as const

export function PresenceDot({ p, size, surface, className = '' }: { p: ShownPresence; size: keyof typeof PRES; surface: string; className?: string }) {
  const mobile = p.state === 'online' && p.mobile
  return (
    <span
      aria-hidden="true"
      title={stateText(p)}
      data-presence={p.invisible ? 'invisible' : mobile ? 'mobile' : p.state}
      className={`absolute inline-flex items-center justify-center ${mobile ? 'rounded-[5px]' : 'rounded-full'} ${PRES[size]} ${surface} ${className}`}
    >
      <PresenceShape p={p} className="size-full" />
    </span>
  )
}

/** The shape alone (the status picker shows it beside each choice). */
export function PresenceShape({ p, className = 'size-3.5' }: { p: ShownPresence; className?: string }) {
  if (p.state === 'offline')
    return (
      <svg viewBox={VIEW} className={`${className} shrink-0 text-pres-offline`} aria-hidden="true">
        <circle cx="8" cy="8" r="4.6" fill="none" stroke="currentColor" strokeWidth="2.8" />
      </svg>
    )
  const sh = p.state === 'online' && p.mobile ? PRESENCE_SHAPES.mobile : PRESENCE_SHAPES[p.state]
  return (
    <svg viewBox={VIEW} className={`${className} shrink-0 ${sh.cls}`} aria-hidden="true">
      <path d={sh.d} fill="currentColor" fillRule="evenodd" />
    </svg>
  )
}

/**
 * An avatar with the network badge (or the group's count) at its corner,
 * the presence indicator, or both; a plain avatar with neither. Bridged
 * people are the only ones with both (their bridge reports presence, §6.12):
 * presence keeps the lower right, where it is for everyone, and the network
 * badge moves up to the upper right.
 */
export function MarkedAvatar({
  name,
  seed,
  url,
  size,
  mark,
  ring,
  presence,
}: {
  name: string
  seed: string
  url?: string | null
  size: 'sm' | 'md' | 'lg'
  mark: AvatarMark
  ring: string
  presence?: ShownPresence | null
}) {
  if (!mark && !presence) return <Avatar name={name} seed={seed} url={url} size={size} />
  const surface = ring === RING.list ? SURFACE.list : ring === RING.panel ? SURFACE.panel : ring === RING.rail ? SURFACE.rail : SURFACE.bg
  return (
    <span className="relative inline-flex shrink-0">
      <Avatar name={name} seed={seed} url={url} size={size} />
      {mark && <NetBadge mark={mark} size={presence ? TOP[size] : size} ring={ring} />}
      {presence && <PresenceDot p={presence} size={size} surface={surface} />}
    </span>
  )
}

/** Ring colours for the places badges sit. The list's follows the row's hover and selection. */
export const RING = {
  bg: 'border-bg',
  panel: 'border-panel',
  rail: 'border-rail',
  list: 'border-rail group-hover/row:border-raised group-aria-[current=page]/row:border-accent-soft',
} as const
