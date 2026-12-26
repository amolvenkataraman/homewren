// SPDX-License-Identifier: AGPL-3.0-or-later
//
// agents.ts: bots and bridged people, as someone about to add one sees them
// (spec §10.6, §11.3, §11.8). Pure helpers, unit-tested in
// test/agents.test.ts; the screens ask with confirmAction.

import type { ConvLevel } from './security'
import type { ReachedHost, User } from './types'
import { bridgeUserOf, isBridgedAddr } from './bridges.ts'
import { networkLabel } from './features.ts'

type Who = Pick<User, 'addr' | 'display_name' | 'kind' | 'bot' | 'bridged'>

/**
 * The lock a bot's hosts give a conversation, as the server computes it
 * (§11.8): nothing reached leaves it as it is; a refused host, or one that
 * decrypts, is red; a passthrough host amber; any other host yellow.
 */
export function botLevel(reaches: ReachedHost[] = []): ConvLevel {
  if (reaches.length === 0) return 'local'
  if (reaches.some((r) => r.action === 'refuse' || r.level === 'compromised')) return 'compromised'
  if (reaches.some((r) => r.level === 'middleman')) return 'middleman'
  return 'platform'
}

/** A bridged person's network: `bridged.net`, else their address's `net/` (§3.2). */
function netOf(u: Who): string {
  if (u.bridged?.net) return u.bridged.net.toLowerCase()
  const b = bridgeUserOf(u.addr)
  if (b) return b.net
  return isBridgedAddr(u.addr) ? u.addr.slice(0, u.addr.indexOf('/')).toLowerCase() : ''
}

/** Whether adding u brings a bot or another network into a conversation. A bridge's own user counts as bridged. */
export function agentKind(u: Who): 'bot' | 'bridged' | null {
  if (u.kind === 'bridged' || isBridgedAddr(u.addr)) return 'bridged'
  if (u.kind === 'bot') return 'bot'
  return null
}

export interface AddWarning {
  title: string
  lines: string[]
  /** The lock the conversation will have at best: show its label. */
  level: ConvLevel
  /** At least this level (a network's company may make it worse). */
  atLeast: boolean
}

/**
 * What to say before adding a bot or a bridged person (apps MUST warn,
 * §10.6 and §11.3). null: an ordinary person, nothing to ask.
 */
export function addWarning(u: Who): AddWarning | null {
  const name = u.display_name || u.addr
  const kind = agentKind(u)
  if (kind === 'bridged') {
    const n = netOf(u)
    const net = n ? networkLabel(n) : 'another network'
    return {
      title: `Add ${name} from ${net}?`,
      lines: [
        `From now on, messages in this conversation also go to ${net}${n ? ` through your ${net} bridge` : ''}, and that network’s servers see them.`,
        'Nothing said before they join is sent.',
      ],
      level: 'platform',
      atLeast: true,
    }
  }
  if (kind === 'bot') {
    const bot = u.bot
    const reaches = bot?.reaches || []
    const lines = [bot ? `A bot run by @${bot.owner}.` : 'A bot.']
    lines.push(bot?.reads === 'all' ? 'It reads every message from now on.' : 'It reads only messages that mention it or reply to it, and commands sent to it.')
    if (reaches.length === 0) {
      lines.push('Its owner says it talks to nothing else, so the lock stays as it is.')
    } else {
      lines.push(`Its owner says it sends what it reads to ${reaches.map((r) => r.host).join(', ')}. The server can’t check this.`)
      if (reaches.some((r) => r.action === 'refuse')) lines.push('One of those is a company this server refuses: an admin approved this bot anyway.')
    }
    return { title: `Add the bot ${name}?`, lines, level: botLevel(reaches), atLeast: false }
  }
  return null
}
