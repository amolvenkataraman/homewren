// SPDX-License-Identifier: AGPL-3.0-or-later
//
// recording.ts: what a call recording says to people (spec §6.9). Pure, so
// the rules and words are easy to check; call.ts holds the state.

/** A `call.recording` frame, as far as we use it. */
export type RecordingFrame = { id: string; state: 'on' | 'off'; by?: string; since?: string; reason?: string; who?: string }

/** The recording this device is showing. */
export type Recording = { id: string; by: string; since: number }

/** Who may record a call here (discovery's `calls.recording`). */
export type RecordingPolicy = 'anyone' | 'starter' | 'off'

/** Who counts as having started a call: on a phone line, whoever answered here (only they can be in it). */
export const isStarter = (call: { by: string; remote?: unknown }, isMe: (addr: string) => boolean) => isMe(call.by) || !!call.remote

/** Whether to offer the button: the server decides again when it's pressed. */
export function mayRecord(policy: RecordingPolicy | undefined, startedByMe: boolean): boolean {
  return policy === 'anyone' || (policy === 'starter' && startedByMe)
}

/** "Recorded by you" / "Recorded by Bob". */
export const recordedBy = (name: string, me: boolean) => `Recorded by ${me ? 'you' : name}`

/** Why the recording is over. "" when the call itself ended: that says it. */
export function endedText(reason: string | undefined, who: string, me: boolean): string {
  const them = who || 'Someone'
  switch (reason) {
    case 'ended':
      return ''
    case 'stopped':
      return `${me ? 'You' : them} stopped the recording`
    case 'unsupported':
      return me ? 'Recording stopped: another app of yours can’t show that a call is recorded' : `Recording stopped: ${them}’s app can’t show that a call is recorded`
    case 'unconfirmed':
      return me ? 'Not recording: another device of yours didn’t confirm' : `Not recording: ${them} may not have been told`
    case 'server':
      return `Not recording: ${them} is on another server`
    case 'max_length':
      return 'Recording stopped: it reached the longest length'
    case 'quota':
      return 'Recording stopped: no room left for this person’s files'
    case 'disk':
      return 'Recording stopped: the server’s disk is nearly full'
    case 'codec':
      return 'Recording stopped: this phone call’s sound can’t be recorded'
    case 'transfer':
      return 'Recording stopped: the call is being passed on'
  }
  return 'Recording stopped because of a problem'
}

const TITLE = '● Recording · '

/** The tab's title while a call is recorded: the mark a tab in the background can still show. */
export function markedTitle(title: string, on: boolean): string {
  const plain = title.startsWith(TITLE) ? title.slice(TITLE.length) : title
  return on ? TITLE + plain : plain
}
