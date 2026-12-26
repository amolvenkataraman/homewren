// SPDX-License-Identifier: AGPL-3.0-or-later
//
// ContactRules.tsx: "Who can message you" (spec §6.10). Per network: what
// happens to strangers, whether people you already talk to and people on
// paired servers get through, and a list of addresses and domains that
// always may. Your reach is set by an admin and shown read-only.

import { useEffect, useState, type FormEvent } from 'react'
import { ApiError, api } from '../lib/api'
import { limitLines } from '../lib/limits'
import { REACH_TEXT, STRANGERS_TEXT, type ContactRules, type NetworkRule, type Strangers } from '../lib/reach'
import { S } from '../lib/store'
import { Spinner, errorText, showError } from './ui'

export default function WhoCanMessage() {
  const [rules, setRules] = useState<ContactRules | null>(null)
  const [failed, setFailed] = useState('')

  useEffect(() => {
    api<ContactRules>('GET', '/me/contact-rules')
      .then(setRules)
      .catch((e) => setFailed(e instanceof ApiError && e.status === 404 ? 'old' : errorText(e)))
  }, [])

  if (failed === 'old') return null // an older server: nothing to set
  if (failed) return <p className="text-sm text-muted">{failed}</p>
  if (!rules)
    return (
      <div className="flex justify-center py-3 text-muted">
        <Spinner />
      </div>
    )

  async function patch(network: string, change: Partial<Pick<NetworkRule, 'strangers' | 'contacts' | 'paired'>>) {
    try {
      setRules(await api<ContactRules>('PATCH', '/me/contact-rules', { body: { networks: { [network]: change } } }))
    } catch (err) {
      showError(err)
    }
  }

  const networks = rules.networks.filter((n) => n.reachable)
  return (
    <div className="space-y-4">
      <p className="text-sm">
        <span className="text-muted">Your account reaches: </span>
        {REACH_TEXT[rules.reach]}
        <span className="text-muted"> (set by an admin)</span>
      </p>
      {limitLines(S.me?.limits).length > 0 && (
        <div className="rounded-xl border border-line p-3 text-sm">
          <p className="font-medium">Your account’s limits</p>
          <ul className="mt-1 list-disc space-y-0.5 pl-5">
            {limitLines(S.me?.limits).map((x) => (
              <li key={x}>{x}</li>
            ))}
          </ul>
          <p className="mt-1.5 text-xs text-muted">Set by an admin of this server.</p>
        </div>
      )}
      {!networks.length && <p className="text-sm text-muted">This server isn’t connected to others yet, so only people on it can message you.</p>}
      {networks.map((n) => (
        <fieldset key={n.network} className="rounded-xl border border-line p-3">
          <legend className="px-1 text-sm font-medium">{n.label}</legend>
          <label className="label" htmlFor={`strangers-${n.network}`}>
            People you don't know
          </label>
          <select
            id={`strangers-${n.network}`}
            className="field"
            value={n.strangers}
            onChange={(e) => patch(n.network, { strangers: e.target.value as Strangers })}
          >
            {(n.network === 'hfcp' || n.network === 'xmpp' ? (['requests', 'refuse'] as const) : (['allow', 'refuse'] as const)).map((v) => (
              <option key={v} value={v}>
                {STRANGERS_TEXT[v]}
              </option>
            ))}
          </select>
          <label className="mt-3 flex min-h-11 items-center gap-3 text-sm">
            <input type="checkbox" checked={n.contacts} onChange={(e) => patch(n.network, { contacts: e.target.checked })} />
            People you already talk to
          </label>
          {n.paired !== undefined && n.paired !== null && (
            <label className="flex min-h-11 items-center gap-3 text-sm">
              <input type="checkbox" checked={!!n.paired} onChange={(e) => patch(n.network, { paired: e.target.checked })} />
              People on servers paired with this one
            </label>
          )}
        </fieldset>
      ))}
      {networks.length > 0 && <AllowList rules={rules} networks={networks} onChange={setRules} />}
    </div>
  )
}

function AllowList({ rules, networks, onChange }: { rules: ContactRules; networks: NetworkRule[]; onChange: (r: ContactRules) => void }) {
  const [network, setNetwork] = useState(networks[0].network)
  const [match, setMatch] = useState('')
  const [busy, setBusy] = useState(false)

  async function reload() {
    onChange(await api<ContactRules>('GET', '/me/contact-rules'))
  }
  async function add(ev: FormEvent) {
    ev.preventDefault()
    if (!match.trim()) return
    setBusy(true)
    try {
      await api('PUT', '/me/contact-rules/allow', { body: { network, match: match.trim() } })
      setMatch('')
      await reload()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  async function remove(n: string, m: string) {
    try {
      await api('DELETE', '/me/contact-rules/allow', { body: { network: n, match: m } })
      await reload()
    } catch (err) {
      showError(err)
    }
  }
  const label = (n: string) => networks.find((x) => x.network === n)?.label || n

  return (
    <div>
      <h4 className="text-sm font-medium">Always let these in</h4>
      <p className="text-xs text-muted">An address (dave@example.com) or a whole domain (example.com).</p>
      <ul className="mt-2 space-y-1">
        {rules.allow.map((a) => (
          <li key={a.network + a.match} className="flex min-h-10 items-center gap-2 rounded-lg bg-raised px-3 text-sm">
            <span className="min-w-0 flex-1 truncate">{a.match}</span>
            <span className="text-xs text-muted">{label(a.network)}</span>
            <button type="button" className="text-xs text-red-600 dark:text-red-400" onClick={() => remove(a.network, a.match)}>
              Remove
            </button>
          </li>
        ))}
      </ul>
      <form onSubmit={add} className="mt-2 flex gap-2">
        {networks.length > 1 && (
          <select className="field w-auto" value={network} onChange={(e) => setNetwork(e.target.value)} aria-label="Network">
            {networks.map((n) => (
              <option key={n.network} value={n.network}>
                {n.label}
              </option>
            ))}
          </select>
        )}
        <input
          className="field min-w-0 flex-1"
          value={match}
          onChange={(e) => setMatch(e.target.value)}
          placeholder="Address or domain"
          aria-label="Address or domain to allow"
          autoCapitalize="none"
          spellCheck={false}
        />
        <button type="submit" className="btn-secondary" disabled={busy || !match.trim()}>
          Add
        </button>
      </form>
    </div>
  )
}
