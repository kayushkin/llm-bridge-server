// Which of the transcript's rows are drawn. A chat opens on its newest rows, and rows
// above them are drawn as the reader scrolls up to them. The rows drawn always run to
// the newest one, so the browser lays them out like any page: nothing has to guess the
// height of a row, and a row never moves because a guess was wrong.

/** How many rows a chat opens with, before the pane is measured. Most chats fill the
 *  pane with fewer; one that does not gets more before the first paint. */
export const ROWS_DRAWN_AT_OPENING = 6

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

/** The first row to draw once more are wanted above: as many again as are drawn, so a
 *  run of one-line rows fills a pane in a few steps. */
export function firstRowAfterAddingAbove(first: number, rowCount: number): number {
  return Math.max(0, first - Math.max(ROWS_DRAWN_AT_OPENING, rowCount - first))
}

export function sameKeys(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((key, position) => key === b[position])
}
