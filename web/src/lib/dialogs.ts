// SPDX-License-Identifier: AGPL-3.0-or-later
//
// dialogs.ts: the browser's Back button closes the dialog on top instead of
// changing the chat behind it (or leaving the app). An open dialog has a
// history entry of its own, `{dialog: id}`, at the page's address. Closing
// it another way takes that entry away again, unless the page has gone
// somewhere else meanwhile.

type Entry = { id: number; close: () => Promise<boolean> }
const stack: Entry[] = []
let lastId = 0
let ours = 0 // history.back() calls of our own, whose popstate is still to come

const top = (): number | undefined => (typeof history === 'undefined' ? undefined : history.state?.dialog)

function back() {
  ours++
  history.back()
}

/** A dialog opened. close asks it to close, and says whether it did. Returns its id. */
export function opened(close: () => Promise<boolean>): number {
  const id = ++lastId
  stack.push({ id, close })
  history.pushState({ dialog: id }, '', location.href)
  return id
}

/** It closed, however that came about. */
export function closed(id: number) {
  const i = stack.findIndex((e) => e.id === id)
  if (i >= 0) stack.splice(i, 1)
  // Later: what closed it may be about to open a chat or another dialog.
  setTimeout(() => {
    if (top() === id) back()
  })
}

/** Is the page on a dialog's own history entry? (App.tsx replaces it when a chat is opened from a dialog.) */
export const onDialogEntry = () => top() !== undefined

if (typeof window !== 'undefined') {
  if (top() !== undefined) history.replaceState(null, '', location.href) // left by a reload
  window.addEventListener('popstate', () => {
    const at = top()
    if (at !== undefined && !stack.some((e) => e.id === at)) {
      if (ours > 0) ours--
      return back() // the entry of a dialog that is gone
    }
    if (ours > 0) {
      ours--
      return
    }
    const last = stack.at(-1)
    if (!last || at === last.id) return
    void last.close().then((done) => {
      if (!done) history.pushState({ dialog: last.id }, '', location.href)
    })
  })
}
