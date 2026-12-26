// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Tier.tsx: chats with people on other networks, and chats missing features
// (spec §6.2 `tier` and `features`, §10.7).
//  - entryNetworks: the networks an external chat reaches. The chat marks
//    that show them (avatar badges, the subtitle, list prefixes, the send
//    button's badge, the toned-down bubbles) are in lib/marks.ts and
//    components/Marks.tsx; the header no longer carries a network chip.
//  - FeatureNotice: one line under the header whenever the chat lacks a
//    feature this app has, for whatever reason (another network, an older
//    server), until dismissed. "Read more" lists them, with the reason.
//  - ChatSection: the same, kept in the conversation's details.
// Missing features are left out of the UI with has() (lib/features.ts).

import { useId, useState } from 'react'
import { FEATURE_INFO, isExternal, missing, networks, networkSummary, type Feature, type NetworkInfo } from '../lib/features'
import { S, sortedMsgs, type Entry } from '../lib/store'
import { Icon, type IconName } from './ui'

/** The other networks this chat reaches (messages' origin.net only when nothing else says). */
export function entryNetworks(e: Entry): NetworkInfo[] {
  if (!isExternal(e.info)) return []
  const origins = sortedMsgs(e)
    .slice(-30)
    .map((m) => {
      const o = m.origin as { net?: unknown } | null | undefined
      return typeof o?.net === 'string' ? o.net : undefined
    })
  return networks(e.info, origins)
}

function FeatureList({ list, wide }: { list: Feature[]; wide?: boolean }) {
  return (
    <ul className={`grid gap-x-6 gap-y-1.5 ${wide ? 'max-w-3xl grid-cols-[repeat(auto-fill,minmax(13rem,1fr))]' : 'grid-cols-1'}`}>
      {list.map((f) => (
        <li key={f} className="flex items-center gap-2 text-sm">
          <Icon name={FEATURE_INFO[f].icon as IconName} className="size-4 shrink-0 opacity-70" />
          {FEATURE_INFO[f].label}
        </li>
      ))}
    </ul>
  )
}

/** Why features are missing, when we can tell. */
function reason(e: Entry): string {
  if (isExternal(e.info)) return `Someone here is on ${networkSummary(entryNetworks(e)).replace(/^Another network$/, 'another network')}, which doesn’t support these.`
  // An HFCP chat without them: another HFCP server in it (an older version, or
  // a feature not yet carried between servers).
  return 'Another server in this chat doesn’t support these yet.'
}

const NOTICE_KEY = 'homewren.featureNotice'
function seenNotices(): Record<string, string> {
  try {
    return JSON.parse(localStorage.getItem(NOTICE_KEY) || '{}') || {}
  } catch {
    return {}
  }
}

/**
 * One line under the header whenever this chat lacks a feature this app has
 * (and again if more go missing). Dismissed per conversation.
 */
export function FeatureNotice({ e }: { e: Entry }) {
  const id = useId()
  const [open, setOpen] = useState(false)
  const [, setTick] = useState(0)
  const gone = missing(e.info, S.disc?.features)
  const sig = gone.join(',')
  if (!gone.length || seenNotices()[e.info.id] === sig) return null
  const dismiss = () => {
    const all = seenNotices()
    all[e.info.id] = sig
    localStorage.setItem(NOTICE_KEY, JSON.stringify(all))
    setTick((t) => t + 1)
  }
  return (
    <div role="note" aria-label="About this chat" className="shrink-0 border-b border-line bg-rail px-3 py-1.5 text-sm sm:px-5">
      <div className="flex items-center gap-2">
        <Icon name="info" className="size-4 shrink-0 text-muted" />
        <p className="min-w-0 flex-1 leading-snug text-muted">
          Some features aren’t available in this chat.{' '}
          <button
            type="button"
            aria-expanded={open}
            aria-controls={id}
            onClick={() => setOpen((o) => !o)}
            className="inline-flex items-center gap-0.5 whitespace-nowrap rounded font-medium text-accent hover:underline dark:text-[#8db4ff]"
          >
            Read more
            <Icon name="chevronDown" className={`size-4 transition-transform ${open ? 'rotate-180' : ''}`} />
          </button>
        </p>
        <button type="button" className="icon-btn -my-1 size-9" onClick={dismiss} aria-label="Dismiss" title="Dismiss">
          <Icon name="close" className="size-4" />
        </button>
      </div>
      <div id={id} hidden={!open} className="pb-1.5 pl-6 pt-2">
        <FeatureList list={gone} wide />
        <p className="mt-2 text-xs text-muted">{reason(e)}</p>
      </div>
    </div>
  )
}

/** The details panel: the network for external chats, and what isn't available in any chat that lacks something. */
export function ChatSection({ e }: { e: Entry }) {
  const gone = missing(e.info, S.disc?.features)
  const ext = isExternal(e.info)
  if (!ext && !gone.length) return null
  return (
    <section>
      <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-muted">{ext ? 'Network' : 'Features'}</h3>
      <div className="rounded-xl bg-raised p-3 text-sm">
        {ext && (
          <p className="mb-2 flex items-center gap-2 font-medium">
            <Icon name="net" className="size-4 shrink-0 text-muted" />
            {networkSummary(entryNetworks(e))}
          </p>
        )}
        {gone.length > 0 && (
          <>
            <p className="mb-2 text-xs text-muted">Not available in this chat:</p>
            <FeatureList list={gone} />
            <p className="mt-2 text-xs text-muted">{reason(e)}</p>
          </>
        )}
      </div>
    </section>
  )
}
