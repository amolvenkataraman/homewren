// SPDX-License-Identifier: AGPL-3.0-or-later
//
// InfoPanel.tsx: members and settings for a conversation, sliding in from
// the right (an overlay on smaller screens, a column on wide ones).
//
// Who may do what (spec §6.3, §6.4): any member can rename a group and add
// people; an owner can remove anyone and change history and federation;
// anyone can leave.

import { useEffect, useRef, useState, type FormEvent } from 'react'
import { addMember, patchConversation, removeMember } from '../lib/actions'
import { S, amOwner, avatarOf, convTitle, isMe, loadMyBridges, myMember, others, sameAddr, shownName, useStore, presenceFor } from '../lib/store'
import { addrLine, isBridgedAddr, portalAdd, relayWarning } from '../lib/bridges'
import type { Federation, History, User } from '../lib/types'
import { Icon, Spinner, confirmAction, showError, toast } from './ui'
import PeoplePicker from './PeoplePicker'
import { searchIn } from './Search'
import { confirmAgentAdd } from './Agents'
import { has, memberNetwork, networkLabel } from '../lib/features'
import { badgeNet, convAvatarMark, headerSubtitle } from '../lib/marks'
import { ChatSection, entryNetworks } from './Tier'
import { MarkedAvatar, RING } from './Marks'
import { stateText } from '../lib/presence'

const badgeMark = (net: string | null, m: { kind?: string }) => (net ? ({ kind: 'net', net } as const) : m.kind === 'bot' ? ({ kind: 'bot' } as const) : null)

export default function InfoPanel({ convId, onClose }: { convId: string; onClose: () => void }) {
  useStore()
  const e = S.convs.get(convId)
  const ref = useRef<HTMLElement>(null)

  const closeRef = useRef(onClose)
  closeRef.current = onClose
  useEffect(() => {
    // Without scrolling to it: the panel is still sliding in from past the right
    // edge, and following it there pushed the conversation list off the left.
    ref.current?.focus({ preventScroll: true })
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape' && !ev.defaultPrevented && !document.querySelector('dialog[open], [role=menu]')) closeRef.current()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])

  if (!e) return null
  const isGroup = e.info.type === 'group'
  const owner = amOwner(e)
  const title = convTitle(e)
  const other = !isGroup ? others(e)[0] : undefined

  return (
    <>
      {/* Backdrop on smaller screens; the panel is a column on wide ones. */}
      <div className="fixed inset-0 z-20 bg-black/40 motion-safe:animate-[pop_150ms_ease-out] xl:hidden" onClick={onClose} aria-hidden="true" />
      <aside
        ref={ref}
        tabIndex={-1}
        aria-label={isGroup ? 'Members and settings' : 'Conversation details'}
        className="fixed inset-y-0 right-0 z-30 flex w-full max-w-sm flex-col border-l border-line bg-panel shadow-2xl focus:outline-none motion-safe:animate-[slide-in_200ms_ease-out] xl:static xl:z-auto xl:w-80 xl:shadow-none"
      >
        <div className="flex h-16 shrink-0 items-center justify-between border-b border-line px-4">
          <h2 className="font-semibold">{isGroup ? 'Group info' : 'Details'}</h2>
          <button type="button" className="icon-btn -mr-2" onClick={onClose} aria-label="Close panel">
            <Icon name="close" />
          </button>
        </div>
        <div className="min-h-0 flex-1 space-y-6 overflow-y-auto p-4">
          <div className="flex flex-col items-center text-center">
            <MarkedAvatar name={title} seed={other?.addr || e.info.id} url={other ? avatarOf(other.addr) : undefined} size="lg" mark={convAvatarMark(e, isMe)} ring={RING.panel} presence={presenceFor(other)} />
            <p className="mt-3 text-lg font-semibold">{title}</p>
            <p className="text-sm text-muted">
              {isGroup
                ? `Group · ${e.info.members.length} members`
                : other
                  ? (presenceFor(other) ? stateText(presenceFor(other)!) + ' · ' : '') + headerSubtitle(e, isMe, entryNetworks(e))
                  : 'Direct message'}
            </p>
          </div>

          <button
            type="button"
            className="btn-secondary w-full"
            onClick={() => {
              if (window.matchMedia('(max-width: 1279px)').matches) onClose()
              searchIn(convId)
            }}
          >
            <Icon name="search" className="size-4" />
            Search in this chat
          </button>

          <ChatSection e={e} />

          {isGroup && <Rename id={convId} current={e.info.title || ''} />}

          <Members id={convId} />

          {isGroup && has(e.info, 'shared_history') && <HistorySetting id={convId} value={e.info.history} owner={owner} />}

          <FederationSetting id={convId} value={e.info.federation} owner={owner} isGroup={isGroup} />

          {isGroup && myMember(e) && <Leave id={convId} />}
        </div>
      </aside>
    </>
  )
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section>
      <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-muted">{title}</h3>
      {children}
    </section>
  )
}

function Rename({ id, current }: { id: string; current: string }) {
  const [v, setV] = useState(current)
  const [busy, setBusy] = useState(false)
  useEffect(() => setV(current), [current])
  async function save(ev: FormEvent) {
    ev.preventDefault()
    setBusy(true)
    try {
      await patchConversation(id, { title: v.trim() })
      toast('Group renamed.', 'info')
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Section title="Name">
      <form onSubmit={save} className="flex gap-2">
        <label htmlFor="rename" className="sr-only">
          Group name
        </label>
        <input id="rename" className="field" value={v} onChange={(ev) => setV(ev.target.value)} maxLength={200} placeholder="Group name" />
        <button type="submit" className="btn-secondary shrink-0" disabled={busy || v.trim() === current}>
          Save
        </button>
      </form>
    </Section>
  )
}

function Members({ id }: { id: string }) {
  useStore()
  const e = S.convs.get(id)!
  const owner = amOwner(e)
  const isGroup = e.info.type === 'group'
  const [adding, setAdding] = useState(false)
  const [busy, setBusy] = useState<string | null>(null)
  // A portal (§10.6): only its owner adds household members, and only when their bridge relays them.
  const portal = portalAdd(e.info, S.me?.addr, S.bridges || [], sameAddr)
  const portalNet = networkLabel(e.info.bridges?.[0]?.net)
  useEffect(() => {
    if (portal !== 'not-portal' && !S.bridges) void loadMyBridges()
  }, [portal])
  const canAdd = isGroup && (portal === 'not-portal' || portal === 'ok')

  async function remove(addr: string, name: string) {
    const ok = await confirmAction({ title: `Remove ${name}?`, body: 'They will stop receiving this group’s messages.', action: 'Remove', danger: true })
    if (!ok) return
    setBusy(addr)
    try {
      await removeMember(id, addr)
    } catch (err) {
      showError(err)
    } finally {
      setBusy(null)
    }
  }
  async function add(u: User) {
    // A bot or someone from another network changes who sees this conversation.
    if (!(await confirmAgentAdd(u))) return
    // In a portal, their messages go out through my bridge under my account.
    if (portal === 'ok' && !(await confirmAction({ title: `Add ${u.display_name || u.addr} to this ${portalNet} chat?`, body: relayWarning(portalNet), action: 'Add' }))) return
    setBusy(u.addr)
    try {
      await addMember(id, u.addr)
      toast(`${u.display_name || u.addr} was added.`, 'info')
    } catch (err) {
      showError(err)
    } finally {
      setBusy(null)
    }
  }

  const members = [...e.info.members].sort((a, b) => Number(isMe(b.addr)) - Number(isMe(a.addr)) || (a.display_name || a.addr).localeCompare(b.display_name || b.addr))
  return (
    <Section title={`Members (${e.info.members.length})`}>
      <ul className="space-y-0.5">
        {members.map((m) => (
          <li key={m.addr} className="flex min-h-12 items-center gap-3 rounded-xl px-1">
            <MarkedAvatar name={shownName(m)} seed={m.addr} url={avatarOf(m.addr)} size="sm" mark={badgeMark(badgeNet(e, m, isMe), m)} ring={RING.panel} presence={presenceFor(m)} />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-sm font-medium">
                {shownName(m)}
                {isMe(m.addr) && <span className="font-normal text-muted"> (you)</span>}
                {presenceFor(m) && <span className="sr-only">, {stateText(presenceFor(m)!).toLowerCase()}</span>}
              </span>
              <span className="block truncate text-xs text-muted">
                {m.kind === 'bot' && 'Bot · '}
                {addrLine(m.addr, S.disc?.domain)}
                {memberNetwork(e.info, m) && ` · ${networkLabel(memberNetwork(e.info, m))}`}
              </span>
            </span>
            {m.role === 'owner' && isGroup && <span className="rounded-full bg-raised px-2 py-0.5 text-xs font-medium text-muted">Owner</span>}
            {isGroup && owner && !isMe(m.addr) && !isBridgedAddr(m.addr) && (
              <button
                type="button"
                className="icon-btn size-10 hover:text-red-600"
                onClick={() => remove(m.addr, m.display_name || m.addr)}
                disabled={busy === m.addr}
                aria-label={`Remove ${m.display_name || m.addr}`}
                title="Remove from group"
              >
                {busy === m.addr ? <Spinner className="size-4" /> : <Icon name="close" className="size-4" />}
              </button>
            )}
          </li>
        ))}
      </ul>
      {isGroup && portal === 'not-owner' && <p className="mt-2 px-1 text-xs text-muted">This chat is on {portalNet} through its owner’s bridge: only they can add people.</p>}
      {isGroup && portal === 'no-relay' && (
        <p className="mt-2 px-1 text-xs text-muted">Your {portalNet} bridge doesn’t carry other people’s messages, so no one else from here can join this chat.</p>
      )}
      {canAdd &&
        (adding ? (
          <div className="mt-3 rounded-xl border border-line p-3">
            <PeoplePicker selected={[]} exclude={e.info.members.map((m) => m.addr)} onPick={add} label="Add someone" autoFocus bridged="group" />
            <button type="button" className="btn-secondary mt-2 w-full" onClick={() => setAdding(false)}>
              Done
            </button>
          </div>
        ) : (
          <button type="button" className="btn-ghost mt-2 w-full" onClick={() => setAdding(true)}>
            <Icon name="plus" className="size-4" /> Add people
          </button>
        ))}
    </Section>
  )
}

function HistorySetting({ id, value, owner }: { id: string; value: History; owner: boolean }) {
  const [busy, setBusy] = useState(false)
  async function set(h: History) {
    if (h === value) return
    if (h === 'shared') {
      const ok = await confirmAction({
        title: 'Share the whole history?',
        body: 'Every current and future member will be able to read all earlier messages, including those from before they joined.',
        action: 'Share history',
      })
      if (!ok) return
    }
    setBusy(true)
    try {
      await patchConversation(id, { history: h })
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  const opts: { v: History; label: string; hint: string }[] = [
    { v: 'joined', label: 'From when they joined', hint: 'New members see messages sent after they were added.' },
    { v: 'shared', label: 'Whole conversation', hint: 'New members can read everything sent before, too.' },
  ]
  return (
    <Section title="Who can read history">
      <div role="radiogroup" aria-label="History visibility" className="space-y-1.5">
        {opts.map((o) => (
          <button
            key={o.v}
            type="button"
            role="radio"
            aria-checked={value === o.v}
            disabled={!owner || busy}
            onClick={() => set(o.v)}
            className={`flex w-full items-start gap-3 rounded-xl border p-3 text-left text-sm disabled:cursor-default ${
              value === o.v ? 'border-accent bg-accent-soft' : 'border-line enabled:hover:bg-raised'
            } ${!owner && value !== o.v ? 'opacity-60' : ''}`}
          >
            <span className={`mt-0.5 size-4 shrink-0 rounded-full border-2 ${value === o.v ? 'border-accent bg-accent' : 'border-muted'}`} aria-hidden="true" />
            <span>
              <span className="block font-medium">{o.label}</span>
              <span className="block text-xs text-muted">{o.hint}</span>
            </span>
          </button>
        ))}
      </div>
      {!owner && <p className="mt-2 text-xs text-muted">Only an owner can change this.</p>}
    </Section>
  )
}

const FED_TEXT: Record<Federation, { label: string; hint: string }> = {
  off: { label: 'Local only', hint: 'Only people on this server can be members.' },
  on: { label: 'Open to federation', hint: 'People on paired servers can be members. Addresses include the server’s domain.' },
  locked: { label: 'Locked', hint: 'Local only again; remote members were removed. Addresses keep the domain.' },
}

function FederationSetting({ id, value, owner, isGroup }: { id: string; value: Federation; owner: boolean; isGroup: boolean }) {
  const [busy, setBusy] = useState(false)
  async function set(f: Federation) {
    if (f === 'on' && value === 'off') {
      const ok = await confirmAction({
        title: 'Open this group to federation?',
        body: 'People on paired servers will be able to join. This can’t be turned back to local-only addresses: you can lock it later, but addresses keep the server’s domain.',
        action: 'Open to federation',
      })
      if (!ok) return
    }
    setBusy(true)
    try {
      await patchConversation(id, { federation: f })
    } catch (err) {
      // e.g. federation.no_domain: the server has no domain.
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  const t = FED_TEXT[value] || FED_TEXT.off
  return (
    <Section title="Federation">
      <div className="flex items-start gap-3 rounded-xl bg-raised p-3 text-sm">
        <Icon name={value === 'on' ? 'globe' : value === 'locked' ? 'lock' : 'server'} className="mt-0.5 size-4 shrink-0 text-muted" />
        <span>
          <span className="block font-medium">{t.label}</span>
          <span className="block text-xs text-muted">{t.hint}</span>
        </span>
      </div>
      {isGroup && owner && (
        <div className="mt-2">
          {value === 'off' && (
            <button type="button" className="btn-secondary w-full" disabled={busy} onClick={() => set('on')}>
              {busy ? <Spinner className="size-4" /> : <Icon name="globe" className="size-4" />} Open to federation
            </button>
          )}
          {value === 'on' && (
            <button type="button" className="btn-secondary w-full" disabled={busy} onClick={() => set('locked')}>
              <Icon name="lock" className="size-4" /> Lock (local only)
            </button>
          )}
          {value === 'locked' && (
            <button type="button" className="btn-secondary w-full" disabled={busy} onClick={() => set('on')}>
              <Icon name="globe" className="size-4" /> Reopen to federation
            </button>
          )}
        </div>
      )}
    </Section>
  )
}

function Leave({ id }: { id: string }) {
  const [busy, setBusy] = useState(false)
  async function leave() {
    const e = S.convs.get(id)
    const me = e && myMember(e)
    if (!e || !me) return
    const ok = await confirmAction({
      title: `Leave “${convTitle(e)}”?`,
      body: 'You’ll stop getting its messages. Someone in the group can add you back.',
      action: 'Leave group',
      danger: true,
    })
    if (!ok) return
    setBusy(true)
    try {
      await removeMember(id, me.addr)
      // The member.removed event drops the conversation and closes this view.
    } catch (err) {
      showError(err)
      setBusy(false)
    }
  }
  return (
    <button type="button" className="btn-secondary w-full text-red-600 dark:text-red-400" onClick={leave} disabled={busy}>
      {busy ? <Spinner className="size-4" /> : <Icon name="logout" className="size-4" />} Leave group
    </button>
  )
}
