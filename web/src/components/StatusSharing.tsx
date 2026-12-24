// SPDX-License-Identifier: AGPL-3.0-or-later
//
// StatusSharing.tsx: Settings › Your status (spec §6.12): whether my status
// also shows to people on other servers and networks, and where it does.

import { useEffect, useState } from 'react'
import { ApiError, api } from '../lib/api'
import { asLevel, shareNote, type Sharing } from '../lib/presence'
import { LevelChip } from './ThirdParty'
import { Icon, Spinner, errorText, showError } from './ui'

export default function StatusSharing() {
  const [s, setS] = useState<Sharing | null>(null)
  const [why, setWhy] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    // An older server never shares: say so rather than fail.
    api<Sharing>('GET', '/me/status-sharing').then(setS, (e) => setWhy(e instanceof ApiError && e.status === 404 ? 'This server shows your status only to people on it.' : errorText(e)))
  }, [])
  async function toggle() {
    if (!s) return
    setBusy(true)
    try {
      setS(await api<Sharing>('PUT', '/me/status-sharing', { body: { enabled: !s.enabled } }))
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  if (why) return <p className="text-sm text-muted">{why}</p>
  if (!s)
    return (
      <div className="flex justify-center py-4 text-muted">
        <Spinner />
      </div>
    )
  return (
    <div className="rounded-xl bg-raised p-3">
      <div className="flex items-center gap-3">
        <Icon name="globe" className="size-5 shrink-0 text-muted" />
        <span className="min-w-0 flex-1 text-sm">
          <span className="block font-medium" id="share-status-label">
            {s.enabled ? 'Shown on other servers and networks' : 'Shown only on this server'}
          </span>
          <span className="block text-xs text-muted">
            People you have a chat with see whether you’re online, away or in do not disturb. Never over an amber or red lock. Invisible looks like offline.
          </span>
        </span>
        <button type="button" className={s.enabled ? 'btn-secondary' : 'btn-primary'} onClick={toggle} disabled={busy} aria-pressed={s.enabled} aria-describedby="share-status-label">
          {busy && <Spinner className="size-4" />}
          {s.enabled ? 'Turn off' : 'Turn on'}
        </button>
      </div>
      {s.connections.length > 0 && (
        <ul className="mt-3 divide-y divide-line border-t border-line" aria-label="Your connections to other servers and networks">
          {s.connections.map((c) => (
            <li key={c.kind + c.name} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 last:pb-0">
              <span className="min-w-0 flex-1 basis-48 text-sm">
                <span className="block truncate font-medium">{c.name}</span>
                <span className="block text-xs text-muted">{shareNote(c)}</span>
              </span>
              <LevelChip level={asLevel(c.level)} />
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
