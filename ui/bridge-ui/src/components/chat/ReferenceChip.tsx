// The one chip every record is drawn as: a pill outline around its name, set
// in the font of the text it sits in, so a reply full of chips still reads as
// prose. It adds a small picture and, only when something is wrong with the
// record, one state word. Hovering or reaching it with Tab shows a peek;
// clicking pins the panel, whose top strip always holds the type, the id with
// Copy, Open when the record has a page, and Close.
//
// A chip whose record has a page is a link to it. A plain click still pins the
// panel, but a middle click, Ctrl or Cmd click, Shift click and the browser's
// own link menu (open in a new tab, copy the address) all work on the page.
//
// Each kind of record supplies what only it knows — its picture, name, state,
// page and panel rows — and draws through this, so a session, a todo and a
// host's own record look and behave alike. Rules in src/referenceChips.ts and
// src/referenceChipStates.ts; looks in styles.css (`.ref-chip*`) and zine.css.

import {
  createContext,
  useContext,
  useEffect,
  useRef,
  useState,
  type FocusEvent,
  type JSX,
  type KeyboardEvent,
  type MouseEvent,
  type PointerEvent,
  type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'
import { shownReferenceId } from '../../referenceChips'
import { PageLink } from '../PageLink'
import type { ReferenceChipStateWord } from '../../referenceChipStates'
import type { ReferenceChipReport } from '../../referenceChipRuns'
import { AnchoredPanel, useAnchoredPanel, useAnchoredPlacement } from './anchoredPanel'
import { ReferenceChipIcon } from './ReferenceChipIcons'

/** What Open does. `href` is the record's page, on this site or another;
 *  `onOpen` is how the host opens the record in place, such as switching the
 *  chat to a session. Give `href` whenever the record has a page: it is what
 *  a middle click or a Ctrl or Cmd click opens in a new tab. With both, a
 *  plain click on Open and the O key use `onOpen`. */
export interface ReferenceChipOpenTarget {
  href?: string
  onOpen?: () => void
  /** The button's words; "Open" when absent. */
  label?: string
}

/** What the hover peek adds under the record's name. It shows only what the
 *  chip already holds: it makes no request. */
export interface ReferenceChipPeek {
  /** The record's whole name, when the chip shows something shorter: a
   *  commit's subject, where the chip says `repo@sha`. */
  title?: string
  /** One line of what changes: state, priority, how long ago. */
  status?: ReactNode
  /** A line or two of the record's own content. */
  content?: ReactNode
}

/** How the pill is drawn. `finished` strikes the name through (a done todo);
 *  `unreachable` is dashed and muted (a record this server cannot or may not
 *  read); `failed` is dashed in the error color (a lookup that failed). */
export type ReferenceChipAppearance = 'record' | 'finished' | 'unreachable' | 'failed'

export interface ReferenceChipProps {
  /** The record's whole id as its store wrote it: what Copy copies. */
  refId: string
  /** `data-ref-kind` on the chip and its panel. */
  kind: string
  /** The word the panel's top strip names the record's type by: "Todo". */
  typeName: string
  glyph: ReactNode
  /** The record's whole name. It wraps like the words around it. */
  label: string
  /** Muted words after the name, for a chip that cannot draw its record:
   *  "couldn’t load", "not found", "no access". */
  note?: string
  state?: ReferenceChipStateWord | null
  appearance?: ReferenceChipAppearance
  /** The connected server the record is on, shown after the name. */
  serverName?: string
  open?: ReferenceChipOpenTarget | null
  peek?: ReferenceChipPeek
  /** The panel's accessible name; "`typeName` details" when absent. */
  panelLabel?: string
  /** A class of the caller's own, added to the chip's. */
  className?: string
  /** The panel's body, under the top strip. */
  children?: ReactNode
}

/** Where a chip says what it drew, for a folded run of chips
 *  (`ReferenceChipRun`) to sum up the ones it hides: each chip reports its id,
 *  state word, look and note when it draws and `undefined` when it goes. Null
 *  everywhere else, and inside a chip's own peek and panel, so a chip drawn in
 *  a panel never reports to the run around the chip that holds it. */
export const ReferenceChipReportContext = createContext<((report: ReferenceChipReport | undefined) => void) | null>(null)

/** How long the pointer rests on a chip before its peek shows. */
const PEEK_DELAY_MILLISECONDS = 320
/** How long "copied" stays up. */
const COPY_NOTICE_MILLISECONDS = 1600

/** U+2060, which forbids a line break on either side of it: it keeps the
 *  picture with the name's first word and the state word with its last. */
const WORD_JOINER = '⁠'

type CopyOutcome = 'idle' | 'copied' | 'failed'

/** A click the browser should handle itself on a link: one that asks for a
 *  new tab or window rather than for the chip. */
function asksForANewTabOrWindow(event: { ctrlKey: boolean; metaKey: boolean; shiftKey: boolean; altKey: boolean }): boolean {
  return event.ctrlKey || event.metaKey || event.shiftKey || event.altKey
}

function typesIntoAField(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  return target.isContentEditable || target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT'
}

export function ReferenceChip({
  refId,
  kind,
  typeName,
  glyph,
  label,
  note,
  state,
  appearance = 'record',
  serverName,
  open: openTarget,
  peek,
  panelLabel,
  className,
  children,
}: ReferenceChipProps): JSX.Element {
  const { open, toggle, close, wrapRef, panelRef, panelStyle } = useAnchoredPanel()
  const [peekShown, setPeekShown] = useState(false)
  const [copyOutcome, setCopyOutcome] = useState<CopyOutcome>('idle')
  const chipRef = useRef<HTMLElement | null>(null)
  const peekRef = useRef<HTMLDivElement | null>(null)
  const pageLinkRef = useRef<HTMLAnchorElement | null>(null)
  const peekTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const peekOnScreen = peekShown && !open
  const peekStyle = useAnchoredPlacement(peekOnScreen, wrapRef, peekRef, { width: 300, height: 110 })

  const reportToRun = useContext(ReferenceChipReportContext)
  const stateWord = state?.word
  const stateTone = state?.tone
  useEffect(() => {
    if (!reportToRun) return
    reportToRun({ refId, state: stateWord && stateTone ? { word: stateWord, tone: stateTone } : null, appearance, note })
    return () => reportToRun(undefined)
  }, [reportToRun, refId, stateWord, stateTone, appearance, note])

  const canOpen = Boolean(openTarget?.onOpen || openTarget?.href)
  const openWords = openTarget?.label ?? 'Open'
  const pageHref = openTarget?.href ?? ''

  const cancelPeekTimer = (): void => {
    if (peekTimer.current !== null) clearTimeout(peekTimer.current)
    peekTimer.current = null
  }
  const showPeekSoon = (): void => {
    cancelPeekTimer()
    peekTimer.current = setTimeout(() => setPeekShown(true), PEEK_DELAY_MILLISECONDS)
  }
  const hidePeek = (): void => {
    cancelPeekTimer()
    setPeekShown(false)
  }

  useEffect(
    () => () => {
      if (peekTimer.current !== null) clearTimeout(peekTimer.current)
      if (copyTimer.current !== null) clearTimeout(copyTimer.current)
    },
    [],
  )

  const copyId = (): void => {
    const settle = (outcome: CopyOutcome): void => {
      setCopyOutcome(outcome)
      if (copyTimer.current !== null) clearTimeout(copyTimer.current)
      copyTimer.current = setTimeout(() => setCopyOutcome('idle'), COPY_NOTICE_MILLISECONDS)
    }
    // No clipboard on a page served without https: say so rather than look
    // as if the id was copied.
    if (!navigator.clipboard) {
      settle('failed')
      return
    }
    navigator.clipboard.writeText(refId).then(
      () => settle('copied'),
      () => settle('failed'),
    )
  }

  const openRecord = (): void => {
    if (!openTarget) return
    if (openTarget.onOpen) {
      close()
      openTarget.onOpen()
      return
    }
    // The link is the one thing that knows how this site opens a page, so the
    // key goes through it instead of setting the address itself.
    pageLinkRef.current?.click()
  }

  /** C copies the id and O opens the record, with no modifier held, so the
   *  browser's own Ctrl+C and Ctrl+O are left alone. */
  const runShortcut = (event: { key: string; ctrlKey: boolean; metaKey: boolean; altKey: boolean; preventDefault: () => void }): void => {
    if (event.ctrlKey || event.metaKey || event.altKey) return
    if (event.key === 'c' || event.key === 'C') {
      event.preventDefault()
      copyId()
    } else if ((event.key === 'o' || event.key === 'O') && canOpen) {
      event.preventDefault()
      openRecord()
    }
  }

  // While the peek is up the keys work from anywhere on the page but a text
  // field, so a pointer resting on a chip does not eat a letter being typed. A
  // key pressed on the chip itself is handled by the chip, below.
  useEffect(() => {
    if (!peekOnScreen) return
    const onKey = (event: globalThis.KeyboardEvent): void => {
      if (typesIntoAField(event.target)) return
      if (event.target instanceof Node && chipRef.current?.contains(event.target)) return
      runShortcut(event)
    }
    // A scroll moves the chip out from under the pointer without telling it.
    const onScroll = (): void => hidePeek()
    document.addEventListener('keydown', onKey)
    window.addEventListener('scroll', onScroll, true)
    return () => {
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('scroll', onScroll, true)
    }
    // The handlers read the newest props through the closure of the render
    // that showed the peek; a peek lasts a moment.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [peekOnScreen])

  const onChipKeyDown = (event: KeyboardEvent<HTMLElement>): void => {
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault()
      hidePeek()
      toggle()
      return
    }
    runShortcut(event)
  }

  const chipClasses = ['ref-chip', 'ref-chip-item']
  if (className) chipClasses.push(className)
  if (appearance !== 'record') chipClasses.push(`ref-chip-${appearance}`)
  if (serverName) chipClasses.push('ref-chip-on-server')
  if (open) chipClasses.push('ref-chip-open')
  if (state) chipClasses.push('ref-chip-loud')

  const chipProps = {
    className: chipClasses.join(' '),
    role: 'button',
    tabIndex: 0,
    'aria-expanded': open,
    'aria-haspopup': 'dialog' as const,
    onClick: (event: MouseEvent<HTMLElement>) => {
      hidePeek()
      // On a link, a click that asks for a new tab or window is the browser's.
      if (pageHref && asksForANewTabOrWindow(event)) return
      event.preventDefault()
      toggle()
    },
    onKeyDown: onChipKeyDown,
    onPointerEnter: (event: PointerEvent<HTMLElement>) => {
      if (event.pointerType === 'mouse') showPeekSoon()
    },
    onPointerLeave: hidePeek,
    onFocus: (event: FocusEvent<HTMLElement>) => {
      if (event.currentTarget.matches(':focus-visible')) showPeekSoon()
    },
    onBlur: hidePeek,
  }

  /** The panel's Open: a link when the record has a page, so it too opens in
   *  a new tab on a middle click; a plain click uses `onOpen` when there is one. */
  const onOpenLinkClick = (event: MouseEvent<HTMLAnchorElement>): void => {
    if (!openTarget?.onOpen || asksForANewTabOrWindow(event)) return
    event.preventDefault()
    openRecord()
  }

  const stateWordElement = state ? <span className={`ref-chip-state ref-chip-state-${state.tone}`}>{state.word}</span> : null
  const chipContent = (
    <>
      {/* The joiner sits inside the picture's own span, which does not
          wrap: a line may break beside a drawn icon even next to a joiner,
          but never inside a span that does not wrap, and never between the
          joiner and the name's first letter. */}
      <span className="ref-chip-glyph" aria-hidden>
        {glyph}
        {WORD_JOINER}
      </span>
      <span className="ref-chip-label">{label}</span>
      {note && <span className="ref-chip-note"> · {note}</span>}
      {serverName && (
        <>
          <span className="ref-chip-joiner" aria-hidden>
            {WORD_JOINER}
          </span>
          <span className="ref-chip-server">{serverName}</span>
        </>
      )}
      {stateWordElement && (
        <>
          <span className="ref-chip-joiner" aria-hidden>
            {WORD_JOINER}
          </span>
          {stateWordElement}
        </>
      )}
    </>
  )
  const copyNotice = copyOutcome === 'copied' ? 'copied' : copyOutcome === 'failed' ? 'couldn’t copy' : ''

  return (
    <span className="ref-chip-wrap" ref={wrapRef} data-ref-kind={kind} data-ref-id={refId} data-ref-server={serverName}>
      {/* An <a> or a <span>, never a <button>: a button is one unbreakable
          box, and a name has to wrap across lines like the words around it.
          It is a link exactly when the record has a page. */}
      {pageHref ? (
        // Through PageLink, so the address carries the base these pages are
        // served under and a middle click opens the right page.
        <PageLink linkRef={(element) => { chipRef.current = element }} href={pageHref} {...chipProps}>
          {chipContent}
        </PageLink>
      ) : (
        <span ref={(element) => { chipRef.current = element }} {...chipProps}>
          {chipContent}
        </span>
      )}
      {openTarget?.href && !openTarget.onOpen && (
        <ReferencePageLink linkRef={pageLinkRef} className="ref-chip-page-link" href={openTarget.href} tabIndex={-1} ariaHidden />
      )}
      {peekOnScreen &&
        createPortal(
          <div
            ref={peekRef}
            className="ref-chip-peek"
            role="tooltip"
            data-ref-id={refId}
            data-ref-kind={kind}
            style={{ top: peekStyle?.top ?? 0, left: peekStyle?.left ?? 0, visibility: peekStyle ? 'visible' : 'hidden' }}
          >
            <div className="ref-chip-peek-title">{peek?.title ?? label}</div>
            <ReferenceChipReportContext.Provider value={null}>
              {(stateWordElement || peek?.status) && (
                <div className="ref-chip-peek-status">
                  {stateWordElement}
                  {peek?.status}
                </div>
              )}
              {peek?.content && <div className="ref-chip-peek-content">{peek.content}</div>}
            </ReferenceChipReportContext.Provider>
            <div className="ref-chip-peek-hint">
              Click to pin · <kbd>C</kbd> copy id
              {canOpen && (
                <>
                  {' '}
                  · <kbd>O</kbd> {openWords.toLowerCase()}
                </>
              )}
              {copyNotice && <span className={`ref-chip-copy-notice ref-chip-copy-notice-${copyOutcome}`}>{copyNotice}</span>}
            </div>
          </div>,
          document.body,
        )}
      {open && (
        <AnchoredPanel panelRef={panelRef} panelStyle={panelStyle} label={panelLabel ?? `${typeName} details`} refId={refId} refKind={kind}>
          <div className="ref-chip-panel-head">
            <span className="ref-chip-glyph" aria-hidden>
              {glyph}
            </span>
            <span className="ref-chip-panel-type">{typeName}</span>
            <code className="ref-chip-panel-id" title={refId}>
              {shownReferenceId(refId)}
            </code>
            <button type="button" className="ref-chip-panel-icon" onClick={copyId} aria-label="Copy id" title="Copy id">
              <ReferenceChipIcon name="copy" />
            </button>
            {copyNotice && <span className={`ref-chip-copy-notice ref-chip-copy-notice-${copyOutcome}`}>{copyNotice}</span>}
            <span className="ref-chip-panel-head-space" />
            {openTarget?.onOpen && !pageHref && (
              <button type="button" className="ref-chip-panel-open" onClick={openRecord}>
                {openWords} <ReferenceChipIcon name="open" />
              </button>
            )}
            {pageHref && (
              <ReferencePageLink className="ref-chip-panel-open" href={pageHref} onClick={onOpenLinkClick}>
                {openWords} <ReferenceChipIcon name="open" />
              </ReferencePageLink>
            )}
            <button type="button" className="ref-chip-panel-icon" onClick={close} aria-label="Close" title="Close">
              <ReferenceChipIcon name="close" />
            </button>
          </div>
          <ReferenceChipReportContext.Provider value={null}>{children}</ReferenceChipReportContext.Provider>
        </AnchoredPanel>
      )}
    </span>
  )
}

/** A link to a record's page, through `PageLink`: another site's opens in a new
 *  tab, and one of this site's goes through the router, which adds the base a
 *  host mounts its pages under. */
function ReferencePageLink({
  href,
  className,
  linkRef,
  tabIndex,
  ariaHidden,
  onClick,
  children,
}: {
  href: string
  className: string
  linkRef?: React.RefObject<HTMLAnchorElement | null>
  tabIndex?: number
  ariaHidden?: boolean
  onClick?: (event: MouseEvent<HTMLAnchorElement>) => void
  children?: ReactNode
}): JSX.Element {
  return (
    <PageLink href={href} className={className} linkRef={linkRef} tabIndex={tabIndex} aria-hidden={ariaHidden} onClick={onClick}>
      {children}
    </PageLink>
  )
}
