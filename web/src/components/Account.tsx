// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Account.tsx: your account (spec §5.3): name, photo, password, the devices
// signed in to it, and notifications for this browser (local only, §6.7).

import { useEffect, useRef, useState, useSyncExternalStore, type FormEvent } from 'react'
import { api, updateSessionUser } from '../lib/api'
import { upload } from '../lib/actions'
import { S, setMe, useStore } from '../lib/store'
import { disableNotifications, enableNotifications, useNotify } from '../lib/notify'
import { LIST_VERSION, customCount, effectiveList, listVersion, onListChange } from '../lib/thirdparty'
import { useWarnings } from '../lib/tpwarn'
import { WarnDetails } from './ThirdParty'
import WhoCanMessage from './ContactRules'
import StatusSharing from './StatusSharing'
import { VoicemailSwitch } from './Voicemail'
import { callsAvailable } from '../lib/call'
import { setLayout, useLayout } from '../lib/layout'
import { MyBridges } from './Bridges'
import LocalAccess from './LocalAccess'
import { fmtListTime } from '../lib/text'
import type { Device, User } from '../lib/types'
import { Avatar, CloseButton, confirmAction, Icon, Modal, showError, Spinner, toast } from './ui'

export default function AccountDialog({
  open,
  onClose,
  onLogout,
  section,
  onOpenChat,
}: {
  open: boolean
  onClose: () => void
  onLogout: () => void
  section?: string
  onOpenChat?: (id: string) => void
}) {
  // Opened at a section (from New chat: "Settings › Bridges").
  useEffect(() => {
    if (open && section) requestAnimationFrame(() => document.getElementById(`settings-${section}`)?.scrollIntoView({ block: 'start' }))
  }, [open, section])
  return (
    <Modal
      open={open}
      onClose={onClose}
      label="Account settings"
      size="lg"
      head={
        <div className="flex items-center justify-between">
          <h2 className="text-lg font-semibold">Account</h2>
          <CloseButton />
        </div>
      }
    >
      <div className="space-y-7">
        <Profile />
        <Section title="Chat layout">
          <LayoutPicker />
        </Section>
        <Section title="Your status">
          <StatusSharing />
        </Section>
        <Notifications />
        {S.me?.voicemail !== undefined && callsAvailable() && (
          <Section title="Calls">
            <VoicemailSwitch />
          </Section>
        )}
        {!S.child && (
          <Section title="Who can message you">
            <WhoCanMessage />
          </Section>
        )}
        <Section title="Bridges" id="settings-bridges">
          <MyBridges onOpenChat={onOpenChat} />
        </Section>
        <Section title="Works without internet" id="settings-local">
          <LocalAccess />
        </Section>
        <ThirdParties />
        <Password />
        <Devices onLogout={onLogout} />
      </div>
    </Modal>
  )
}

function LayoutPicker() {
  const layout = useLayout()
  return (
    <div className="grid grid-cols-2 gap-2">
      {([
        ['bubbles', 'Bubbles', 'iMessage & Google Messages style'],
        ['discord', 'Discord', 'Left-aligned cozy rows'],
      ] as const).map(([id, title, desc]) => {
        const active = layout === id
        return (
          <button
            key={id}
            type="button"
            aria-pressed={active}
            onClick={() => setLayout(id)}
            className={`rounded-xl border px-3.5 py-2.5 text-left transition-colors ${
              active ? 'border-accent bg-accent-soft text-fg' : 'border-line bg-panel text-fg hover:bg-raised'
            }`}
          >
            <div className="text-sm font-semibold">{title}</div>
            <div className="text-xs text-muted">{desc}</div>
          </button>
        )
      })}
    </div>
  )
}

function Section({ title, children, id }: { title: string; children: React.ReactNode; id?: string }) {
  return (
    <section id={id} className="scroll-mt-2">
      <h3 className="mb-2.5 text-xs font-semibold uppercase tracking-wide text-muted">{title}</h3>
      {children}
    </section>
  )
}

function applyMe(u: User) {
  setMe(u)
  updateSessionUser({ ...S.me!, ...u })
}

function Profile() {
  useStore()
  const me = S.me!
  const [name, setName] = useState(me.display_name)
  const [busy, setBusy] = useState<'' | 'name' | 'photo'>('')
  const file = useRef<HTMLInputElement>(null)

  async function saveName(ev: FormEvent) {
    ev.preventDefault()
    setBusy('name')
    try {
      applyMe(await api<User>('PATCH', '/me', { body: { display_name: name.trim() } }))
      toast('Name saved.', 'info')
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  async function setPhoto(f: File | undefined) {
    if (!f) return
    if (!f.type.startsWith('image/')) return showError(new Error('Choose an image for your photo.'))
    setBusy('photo')
    try {
      const ref = await upload(f)
      applyMe(await api<User>('PATCH', '/me', { body: { avatar: ref.id } }))
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
      if (file.current) file.current.value = ''
    }
  }
  async function removePhoto() {
    setBusy('photo')
    try {
      applyMe(await api<User>('PATCH', '/me', { body: { avatar: null } }))
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }

  return (
    <Section title="Profile">
      <div className="flex items-center gap-4">
        <Avatar name={me.display_name || me.addr} seed={me.addr} url={me.avatar_url} size="xl" />
        <div className="flex flex-wrap gap-2">
          <button type="button" className="btn-secondary" onClick={() => file.current?.click()} disabled={busy === 'photo'}>
            {busy === 'photo' ? <Spinner className="size-4" /> : <Icon name="attach" className="size-4" />} {me.avatar ? 'Change photo' : 'Add photo'}
          </button>
          {me.avatar && (
            <button type="button" className="btn-secondary" onClick={removePhoto} disabled={busy === 'photo'}>
              Remove
            </button>
          )}
          <input ref={file} type="file" accept="image/*" className="hidden" onChange={(e) => setPhoto(e.target.files?.[0])} tabIndex={-1} aria-hidden="true" />
        </div>
      </div>
      <form onSubmit={saveName} className="mt-4">
        <label htmlFor="acct-name" className="label">
          Display name
        </label>
        <div className="flex gap-2">
          <input id="acct-name" className="field" value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoComplete="name" />
          <button type="submit" className="btn-secondary shrink-0" disabled={busy === 'name' || !name.trim() || name.trim() === me.display_name}>
            Save
          </button>
        </div>
        <p className="mt-1.5 text-xs text-muted">Username @{me.addr} can’t be changed.</p>
      </form>
    </Section>
  )
}

function Notifications() {
  const st = useNotify()
  const [busy, setBusy] = useState(false)
  const blocked = st.supported && st.permission === 'denied'
  async function toggle() {
    if (st.enabled) return disableNotifications()
    setBusy(true)
    try {
      // From the click: the browser's permission prompt needs the gesture.
      await enableNotifications()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Section title="Notifications">
      <div className="flex items-center gap-3 rounded-xl bg-raised p-3">
        <Icon name="bell" className="size-5 shrink-0 text-muted" />
        <span className="min-w-0 flex-1 text-sm">
          <span className="block font-medium">{st.enabled ? 'On for this browser' : 'Off for this browser'}</span>
          <span className="block text-xs text-muted">
            Shown while Chat is open, even in a background tab. When Chat is closed, nothing reaches this browser: Chat never relays through
            Google, Apple or Mozilla push services.
          </span>
          {(blocked || !st.supported) && (
            <span className={`mt-1 block text-xs font-medium ${blocked ? 'text-red-600 dark:text-red-400' : 'text-fg'}`} role="status">
              {blocked
                ? 'Blocked in this browser’s site settings for this page. Allow notifications there, then turn them on here.'
                : 'This browser can’t show notifications for this page (it needs a secure https:// address).'}
            </span>
          )}
        </span>
        <button
          type="button"
          className={st.enabled ? 'btn-secondary' : 'btn-primary'}
          onClick={toggle}
          disabled={busy || blocked || !st.supported}
          aria-pressed={st.enabled}
        >
          {busy && <Spinner className="size-4" />}
          {st.enabled ? 'Turn off' : 'Turn on'}
        </button>
      </div>
    </Section>
  )
}

/** The guarantee, visible (spec §5.4). */
function ThirdParties() {
  useSyncExternalStore(onListChange, listVersion)
  const warns = useWarnings()
  const added = customCount()
  const all = effectiveList()
  const refusedN = all.filter((e) => e.action === 'refuse').length
  return (
    <Section title="Third parties">
      <div className="flex items-start gap-3 rounded-xl bg-raised p-3">
        <Icon name="shield" className="mt-0.5 size-5 shrink-0 text-muted" />
        <span className="min-w-0 flex-1 text-sm">
          <span className="block font-medium">Third parties refused: {refusedN} hosts</span>
          <span className="block text-xs text-muted">
            Push services, public STUN/TURN, big-tech services, analytics and the like are never contacted. Tunnels, app hosting and cloud ({all.length - refusedN}{' '}
            more) are allowed but shown as a warning. List {LIST_VERSION}
            {added ? `, plus ${added} added by your server` : ''}.
          </span>
        </span>
      </div>
      {warns.length > 0 && (
        <div className="mt-3">
          <WarnDetails list={warns} />
        </div>
      )}
    </Section>
  )
}

function Password() {
  const [old, setOld] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const [busy, setBusy] = useState(false)
  const mismatch = !!again && next !== again
  async function submit(ev: FormEvent) {
    ev.preventDefault()
    setBusy(true)
    try {
      await api('POST', '/me/password', { body: { old, new: next } })
      setOld('')
      setNext('')
      setAgain('')
      toast('Password changed. Your other devices were signed out.', 'info')
      window.dispatchEvent(new Event('homewren:devices'))
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Section title="Password">
      <form onSubmit={submit} className="grid gap-3 sm:grid-cols-3">
        {/* A hidden username helps password managers file the new password. */}
        <input type="text" autoComplete="username" value={S.me?.addr || ''} readOnly hidden />
        <div>
          <label htmlFor="pw-old" className="label">
            Current
          </label>
          <input id="pw-old" type="password" className="field" value={old} onChange={(e) => setOld(e.target.value)} autoComplete="current-password" />
        </div>
        <div>
          <label htmlFor="pw-new" className="label">
            New
          </label>
          <input id="pw-new" type="password" className="field" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" minLength={8} />
        </div>
        <div>
          <label htmlFor="pw-again" className="label">
            New, again
          </label>
          <input id="pw-again" type="password" className="field" value={again} onChange={(e) => setAgain(e.target.value)} autoComplete="new-password" aria-invalid={mismatch} />
        </div>
        <div className="flex items-center gap-3 sm:col-span-3">
          <button type="submit" className="btn-secondary" disabled={busy || !old || next.length < 8 || next !== again}>
            {busy && <Spinner className="size-4" />} Change password
          </button>
          <span className="text-xs text-muted" role={mismatch ? 'alert' : undefined}>
            {mismatch ? 'The new passwords don’t match.' : 'At least 8 characters.'}
          </span>
        </div>
      </form>
    </Section>
  )
}

function Devices({ onLogout }: { onLogout: () => void }) {
  const [list, setList] = useState<Device[] | null>(null)
  const [busy, setBusy] = useState('')
  const load = () => api<Device[]>('GET', '/me/devices').then((d) => setList(d || []), showError)
  useEffect(() => {
    void load()
    const again = () => void load()
    window.addEventListener('homewren:devices', again) // a new password signed the others out
    return () => window.removeEventListener('homewren:devices', again)
  }, [])
  async function revoke(d: Device) {
    const ok = await confirmAction({
      title: `Sign out “${d.name || 'this device'}”?`,
      body: 'It will need your password to sign in again.',
      action: 'Sign out device',
      danger: true,
    })
    if (!ok) return
    setBusy(d.id)
    try {
      await api('DELETE', `/me/devices/${encodeURIComponent(d.id)}`)
      await load()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  return (
    <Section title="Signed-in devices">
      {!list ? (
        <div className="flex justify-center py-4 text-muted">
          <Spinner />
        </div>
      ) : (
        <ul className="divide-y divide-line rounded-xl border border-line">
          {list.map((d) => (
            <li key={d.id} className="flex min-h-14 items-center gap-3 px-3 py-2">
              <Icon name="server" className="size-4 shrink-0 text-muted" />
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-2 text-sm font-medium">
                  <span className="truncate">{d.name || 'Unnamed device'}</span>
                  {d.current && <span className="shrink-0 rounded-full bg-accent-soft px-2 py-0.5 text-xs font-medium">This device</span>}
                </span>
                <span className="block text-xs text-muted">
                  {d.last_seen ? `Last active ${fmtListTime(d.last_seen)}` : 'Not seen yet'} · signed in {fmtListTime(d.created_at)}
                </span>
              </span>
              {d.current ? (
                <button type="button" className="btn-secondary min-h-10 text-sm" onClick={onLogout}>
                  Log out
                </button>
              ) : (
                <button type="button" className="btn-secondary min-h-10 text-sm text-red-600 dark:text-red-400" onClick={() => revoke(d)} disabled={busy === d.id}>
                  {busy === d.id && <Spinner className="size-4" />} Sign out
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}
