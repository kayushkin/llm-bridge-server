import { useCallback, useImperativeHandle, useMemo, useRef, useState, type MouseEvent, type ReactElement, type Ref } from 'react'
import {
  FOLLOWING_THE_END_WITHIN_PIXELS,
  distanceFromTheEnd,
  followsTheEndAfterScroll,
  type TranscriptScrollMetrics,
} from '../../transcriptFollowing'
import {
  MOST_ROWS_KEPT_AT_THE_END,
  firstRowAfterAddingAbove,
  firstRowToDraw,
  sameKeys,
} from '../../transcriptWindow'
import { useBeforePaintEffect } from '../../useBeforePaintEffect'
import styles from './Chat.module.css'

/** Screens of rows kept above the reader after a draw, as a chat opens: enough that the
 *  pane is full, and no more, because a chat is not on screen until these are drawn. */
const SCREENS_ABOVE_AFTER_A_DRAW = 0.25
/** Screens of rows a scroll reaches for, so the reader does not catch up with them. The
 *  scroll to the end that opens a chat is the first, so they are drawn a frame after it. */
const SCREENS_ABOVE_WHILE_SCROLLING = 3
/** Screens of rows above a reader at the end that older turns are asked for to fill. A
 *  page of turns is counted in entries, nearly all of them steps folded out of sight, so a
 *  page can be one prompt and three lines of answer: measured 2026-12-28, 95 of a chat's
 *  1,409 entries were text. Such a pane cannot be scrolled, so no scroll would ask. */
const SCREENS_LOADED_ABOVE_THE_END = 1
/** Screens kept when rows far above a reader at the end are let go. More than a draw
 *  asks for, so letting go never makes the next draw add them back. */
const SCREENS_KEPT_AT_THE_END = 4

export interface TranscriptScrollerHandle {
  jumpToLatest: () => void
}

/** Where the reader is: the parts of the transcript at the top of the view, the deepest
 *  first, each with its distance from the top of the rows. */
interface ReadingPlace {
  parts: { element: Element; offset: number }[]
  rowsHeight: number
}

const MOST_PARTS_IN_A_PLACE = 8

/** What a reader presses to open something in a row: a folded box, a preview, "show all". */
const OPENS_SOMETHING = 'summary, button, a, [role="button"]'
/** How long after such a press the rows growing is still its doing when new rows have
 *  come in meanwhile. With none, growth stays its doing: a preview can take seconds. */
const PRESS_LASTS_MS = 1000

/** `firstRow` is where the rows begin, after the button that asks for older ones: that
 *  button stays at the top while rows come in under it, so it is never the place. */
function readingPlaceAt(rows: Element, firstRow: Element | null, viewTop: number): ReadingPlace {
  const rowsBox = rows.getBoundingClientRect()
  const parts: ReadingPlace['parts'] = []
  let part = firstRow
  while (parts.length < MOST_PARTS_IN_A_PLACE) {
    while (part && part.getBoundingClientRect().bottom <= viewTop) part = part.nextElementSibling
    if (!part) break
    const { top } = part.getBoundingClientRect()
    parts.unshift({ element: part, offset: top - rowsBox.top })
    if (top >= viewTop) break
    part = part.firstElementChild
  }
  return { parts, rowsHeight: rowsBox.height }
}

/** How far down the rows the reader's place has moved since it was remembered. When
 *  nothing of it is left on the page, what was drawn above it decides. */
function placeMovedBy(place: ReadingPlace, rows: Element): number {
  const rowsBox = rows.getBoundingClientRect()
  const part = place.parts.find(({ element }) => element.isConnected && element.getClientRects().length > 0)
  if (!part) return rowsBox.height - place.rowsHeight
  return part.element.getBoundingClientRect().top - rowsBox.top - part.offset
}

/**
 * The transcript's scrolling element. It opens at the newest row, keeps the end in view
 * while the reader is there, and otherwise keeps what they are reading where it is.
 *
 * Every correction happens before the browser paints: in the commit that changed the
 * rows, and in the ResizeObserver for a change that is no commit of ours (a picture that
 * loaded, a box that opened, the answer tray taking height from the pane). So growth and
 * the scroll that answers it are one frame. The virtual list this replaced placed each
 * row by a guessed height and corrected it a frame or more later: measured 2026-12-28,
 * opening a chat at work moved its text 14,561px over four jumps.
 *
 * The browser's own scroll anchoring is off (`overflow-anchor` in styles.css), since two
 * corrections of one change would move the text twice, and Safari has none.
 *
 * Mount it with a key per chat: a new chat is a new place to read.
 */
export function TranscriptScroller({
  rows,
  more,
  loadOlder,
  onFollowingTheEndChange,
  handle,
}: {
  /** The rows, oldest first, each with a key no other row has. */
  rows: readonly ReactElement[]
  /** The server holds turns older than these. */
  more: boolean
  loadOlder: () => void
  onFollowingTheEndChange: (follows: boolean) => void
  handle?: Ref<TranscriptScrollerHandle>
}) {
  const keys = useMemo(() => rows.map((row) => String(row.key)), [rows])
  const [drawnKeys, setDrawnKeys] = useState<readonly string[]>([])
  const first = firstRowToDraw(keys, drawnKeys)
  const nowDrawn = useMemo(() => keys.slice(first), [keys, first])
  if (!sameKeys(drawnKeys, nowDrawn)) setDrawnKeys(nowDrawn)

  const scrollerElement = useRef<HTMLDivElement>(null)
  const rowsElement = useRef<HTMLDivElement>(null)
  const loadOlderButton = useRef<HTMLButtonElement>(null)
  const following = useRef(true)
  const previous = useRef<TranscriptScrollMetrics>({ scrollTop: 0, scrollHeight: 0, clientHeight: 0 })
  const place = useRef<ReadingPlace | null>(null)
  // The reader's last press on something that opens, or null once that is over. What they
  // opened at the end of a chat must stay under their pointer, not be scrolled past to
  // keep the end in view. `rowsHeightAtTheEnd` is how tall the rows were with their end in
  // view, so what they have grown by since is what the reader opened.
  const pressed = useRef<{ at: number; rowsHeightAtTheEnd: number } | null>(null)
  // Rows that do not fill the pane stand at its lower edge in a chat that had older turns
  // to load, so those come in above the newest ones without pushing them down. It stays so
  // once all are loaded: going back to the top would be the move this avoids.
  const [hadOlderTurns, setHadOlderTurns] = useState(more)
  if (more && !hadOlderTurns) setHadOlderTurns(true)
  // Whether this chat has asked for older turns. It is on screen by then, so a page that
  // lands is drawn as far up as turns are asked for. Rows held back would end the asking,
  // since nothing scrolls when no row is added.
  const askedForOlderTurns = useRef(false)
  const askForOlderTurns = () => {
    askedForOlderTurns.current = true
    loadOlder()
  }

  const setFollowing = useCallback(
    (follows: boolean) => {
      if (following.current === follows) return
      following.current = follows
      onFollowingTheEndChange(follows)
    },
    [onFollowingTheEndChange],
  )

  const keepPlace = useCallback(() => {
    const scroller = scrollerElement.current
    const rowsBox = rowsElement.current
    if (!scroller || !rowsBox) return
    // A scroll whose event has not been handled yet: ask first whether it left the end.
    if (scroller.scrollTop !== previous.current.scrollTop) {
      setFollowing(followsTheEndAfterScroll(following.current, previous.current, scroller))
    }
    const { scrollHeight, clientHeight } = scroller
    const opened = pressed.current
      ? Math.max(0, rowsBox.getBoundingClientRect().height - pressed.current.rowsHeightAtTheEnd)
      : 0
    if (opened > FOLLOWING_THE_END_WITHIN_PIXELS) setFollowing(false)
    if (following.current) {
      // Only for a change of size. A scroll alone is the reader's, and to answer it here
      // would take the page out from under their finger.
      if (scrollHeight !== previous.current.scrollHeight || clientHeight !== previous.current.clientHeight) {
        scroller.scrollTop = scrollHeight - clientHeight - opened
      }
      place.current = null
    } else {
      const moved = place.current ? placeMovedBy(place.current, rowsBox) : 0
      if (moved !== 0) scroller.scrollTop += moved
      const firstRow = loadOlderButton.current ? loadOlderButton.current.nextElementSibling : rowsBox.firstElementChild
      place.current = readingPlaceAt(rowsBox, firstRow, scroller.getBoundingClientRect().top)
    }
    previous.current = { scrollTop: scroller.scrollTop, scrollHeight, clientHeight }
  }, [setFollowing])

  /** Draws more rows above the reader, or asks for older turns when every row is drawn. */
  const reachAbove = (screens: number) => {
    const scroller = scrollerElement.current
    const rowsBox = rowsElement.current
    if (!scroller || !rowsBox) return
    // Of the rows, not of the scroller, which is never less than the pane's own height.
    const rowsHeight = rowsBox.getBoundingClientRect().height
    const unfilled = Math.max(0, scroller.clientHeight - rowsHeight)
    const spaceToFill = (screensAbove: number) => unfilled + scroller.clientHeight * screensAbove - scroller.scrollTop
    if (first > 0) {
      const space = spaceToFill(screens)
      if (space > 0) setDrawnKeys(keys.slice(firstRowAfterAddingAbove(first, keys.length, space, rowsHeight)))
    } else if (more && spaceToFill(following.current ? SCREENS_LOADED_ABOVE_THE_END : screens) > 0) {
      askForOlderTurns()
    }
  }

  const letGoOfRowsFarAbove = () => {
    const scroller = scrollerElement.current
    const lastRow = rowsElement.current?.lastElementChild
    if (!scroller || !lastRow || !following.current || nowDrawn.length <= MOST_ROWS_KEPT_AT_THE_END) return
    const end = lastRow.getBoundingClientRect().bottom
    let kept = 1
    let row: Element | null = lastRow
    while (row && kept < nowDrawn.length && end - row.getBoundingClientRect().top < scroller.clientHeight * SCREENS_KEPT_AT_THE_END) {
      row = row.previousElementSibling
      kept++
    }
    if (kept < nowDrawn.length) setDrawnKeys(nowDrawn.slice(-kept))
  }

  const settle = () => {
    keepPlace()
    reachAbove(askedForOlderTurns.current ? SCREENS_LOADED_ABOVE_THE_END : SCREENS_ABOVE_AFTER_A_DRAW)
    letGoOfRowsFarAbove()
  }
  const settledRows = useRef(rows)
  const settleAfterResize = useRef(settle)
  useBeforePaintEffect(() => {
    settleAfterResize.current = settle
    if (settledRows.current !== rows) {
      settledRows.current = rows
      if (pressed.current && performance.now() - pressed.current.at > PRESS_LASTS_MS) pressed.current = null
    }
    settle()
  })
  // Watching from before the first paint: a shared picture takes its place in the draw
  // after the one that opens the chat, and that growth is answered in the same frame.
  useBeforePaintEffect(() => {
    const observer = new ResizeObserver(() => settleAfterResize.current())
    observer.observe(scrollerElement.current!)
    observer.observe(rowsElement.current!)
    return () => observer.disconnect()
  }, [])

  useImperativeHandle(handle, () => ({
    jumpToLatest: () => {
      const scroller = scrollerElement.current
      if (!scroller) return
      pressed.current = null
      scroller.scrollTop = scroller.scrollHeight
      keepPlace()
    },
  }), [keepPlace])

  return (
    <div
      ref={scrollerElement}
      className="bc-turns-body"
      onScroll={() => {
        keepPlace()
        reachAbove(SCREENS_ABOVE_WHILE_SCROLLING)
      }}
    >
      <div
        ref={rowsElement}
        className="bc-turns-rows"
        data-had-older-turns={hadOlderTurns}
        onClickCapture={(event: MouseEvent<HTMLDivElement>) => {
          if (!(event.target as Element).closest(OPENS_SOMETHING)) return
          pressed.current = {
            at: performance.now(),
            rowsHeightAtTheEnd: event.currentTarget.getBoundingClientRect().height - distanceFromTheEnd(scrollerElement.current!),
          }
        }}
      >
        {/* Kept while rows above wait to be drawn, not only while the server holds more:
            taken away as older turns land, it would pull up a reader at the very top. */}
        {(first > 0 || more) && (
          <button
            ref={loadOlderButton}
            className={styles.loadOlder}
            onClick={first > 0 ? () => reachAbove(SCREENS_ABOVE_WHILE_SCROLLING) : askForOlderTurns}
          >
            ↑ Load older messages
          </button>
        )}
        {rows.slice(first)}
      </div>
    </div>
  )
}
