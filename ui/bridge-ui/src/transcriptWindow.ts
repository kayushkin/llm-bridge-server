import type { Entry } from '@kayushkin/chat-core'

// Which of the transcript's rows are drawn. A chat opens on its newest rows, and rows
// above them are drawn as the reader scrolls up to them. The rows drawn always run to
// the newest one, so the browser lays them out like any page: nothing has to guess the
// height of a row, and a row never moves because a guess was wrong.

/** How many rows a chat opens with, before the pane is measured. Most chats fill the
 *  pane with fewer; one that does not gets more before the first paint. */
export const ROWS_DRAWN_AT_OPENING = 6

const FEWEST_ROWS_ADDED = 3
const MOST_ROWS_ADDED_PER_ROW_DRAWN = 3

/** Above this many rows, the ones far above a reader at the end are let go. */
export const MOST_ROWS_KEPT_AT_THE_END = 40

/** The index of the first row to draw.
 *
 *  `drawnBefore` holds the keys of the rows drawn last time, oldest first; it is empty
 *  when the chat opens. The first of them stays the first, so rows that arrive above it
 *  wait until the reader reaches them. A page of history can join the oldest drawn reply
 *  to the turns before it, which gives that row a new key; the row that then stands as
 *  far above the first one still there is the same reply. */
export function firstRowToDraw(keys: readonly string[], drawnBefore: readonly string[]): number {
  const positions = new Map(keys.map((key, position) => [key, position]))
  for (let lost = 0; lost < drawnBefore.length; lost++) {
    const position = positions.get(drawnBefore[lost]!)
    if (position !== undefined) return Math.max(0, position - lost)
  }
  return Math.max(0, keys.length - ROWS_DRAWN_AT_OPENING)
}

/** The first row to draw once `space` pixels above the rows drawn are to be filled: as
 *  many more as fill it if they are as tall as the drawn ones are on average. Each step
 *  adds at least `FEWEST_ROWS_ADDED`, since a tall reply says little about the short rows
 *  before it, and at most three for each one drawn, since a short one says as little.
 *  Every step before the first paint lays the page out again, so this aims to fill a pane
 *  in one or two. */
export function firstRowAfterAddingAbove(
  first: number,
  rowCount: number,
  space: number,
  drawnRowsHeight: number,
): number {
  const drawn = rowCount - first
  const wanted = Math.ceil((space * drawn) / Math.max(1, drawnRowsHeight))
  const most = Math.max(ROWS_DRAWN_AT_OPENING, drawn * MOST_ROWS_ADDED_PER_ROW_DRAWN)
  return Math.max(0, first - Math.min(most, Math.max(FEWEST_ROWS_ADDED, wanted)))
}

export function sameKeys(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((key, position) => key === b[position])
}

/** Whether a chat that is still loading holds nothing but what its event stream replayed.
 *
 *  Opening a chat asks for its newest page and for its stream at once, and the stream
 *  begins by replaying the turn in progress. Either can land first. That turn drawn alone
 *  is pushed down the pane when the page arrives a moment later, so the pane waits for the
 *  page. A copy kept from an earlier visit holds page entries, and it is drawn at once, as is
 *  a message this browser is sending. */
export function holdsOnlyTheReplayedTurn(entries: Readonly<Record<string, Entry>>): boolean {
  return Object.values(entries).every((entry) => entry.origin === 'live' && !isBeingSent(entry))
}

/** Whether this is the row the browser drew for a message before the server answered. */
export function isBeingSent(entry: Pick<Entry, 'raw'>): boolean {
  return (entry.raw as { optimistic?: boolean } | undefined)?.optimistic === true
}
