// SPDX-License-Identifier: AGPL-3.0-or-later
//
// callgrid.ts: how the people in a call share the screen, so that no part of
// it is left empty: an odd last row is filled, or centred when filling it
// would make one face much larger than the others.

export interface CallGrid {
  grid: string
  /** Extra classes for the tile at this place. */
  tile: (i: number) => string
}

/** The stage above a chat (wide screens). Its container is named "stage". */
export function stageGrid(n: number): CallGrid {
  if (n <= 1) return { grid: 'grid-cols-1', tile: () => '' }
  // Side by side where that leaves room for faces, else two over one.
  if (n === 3) return { grid: 'grid-cols-2 @3xl/stage:grid-cols-3', tile: (i) => (i === 2 ? 'col-span-2 @3xl/stage:col-span-1' : '') }
  if (n <= 4) return { grid: 'grid-cols-2', tile: () => '' }
  // Threes, each two of six columns wide, so a last row of one or two can sit in the middle.
  const first = n - (n % 3 || 3)
  const start = { 1: ' col-start-3', 2: ' col-start-2' }[n % 3] || ''
  return { grid: 'grid-cols-6', tile: (i) => 'col-span-2' + (i === first ? start : '') }
}

/** A group call on a phone: two columns; more than four scroll. */
export function phoneGrid(n: number): CallGrid {
  const grid = n <= 1 ? 'grid-cols-1' : n === 2 ? 'grid-cols-1 grid-rows-2' : n <= 4 ? 'grid-cols-2 grid-rows-2' : 'grid-cols-2 auto-rows-[minmax(11rem,1fr)] overflow-y-auto'
  return { grid, tile: (i) => (n > 2 && n % 2 === 1 && i === n - 1 ? 'col-span-2' : '') }
}
