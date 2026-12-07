// The message box's `#` picker: typing `#` and a few words offers records of
// every type reference-store can search, and picking one puts the record's id
// in the box, so the agent reads exactly what the chip names. Each record
// picked is drawn as its chip above the box while its id is still in the text.
// The rules are in src/referenceMentions.ts; this file fetches and draws.

import { useContext, useEffect, useId, useLayoutEffect, useRef, useState, type JSX, type KeyboardEvent, type RefObject } from 'react'
import { useReferenceTypes } from '@kayushkin/chat-core'
import { BridgeContext } from '../../context'
import { referenceTypeName, shownReferenceId } from '../../referenceChips'
import {
  activeReferenceMentionQuery,
  insertReferenceMention,
  referenceMentionQueryIsSearchable,
  referenceMentionsStillInDraft,
  searchReferenceMentions,
  type ReferenceMentionCandidate,
} from '../../referenceMentions'
import { RefChip } from './RefChip'

/** The character that starts a record query in the message box. */
export const COMPOSER_REFERENCE_TRIGGER = '#'

/** How long typing must pause before every store is asked. */
const SEARCH_PAUSE_MILLISECONDS = 200

interface ActiveQuery {
  start: number
  query: string
}

/** What the last search for the open query said. `query` is the text it was
 *  asked for, so a stale answer is never shown against newer typing. */
interface SearchState {
  query: string
  candidates: ReferenceMentionCandidate[]
  problems: string[]
  failure: string | null
}

export interface ComposerReferencePicker {
  /** False when the host carries no reference-store: there is nothing to ask,
   *  and `#` stays an ordinary character. */
  available: boolean
  /** Call from the text box's `onChange`, after the draft is set. */
  onTextChanged: (text: string, caret: number) => void
  /** Call from the text box's `onSelect`: the caret moved. */
  onCaretMoved: (text: string, caret: number) => void
  /** Call first from the text box's `onKeyDown`; true means the picker used
   *  the key and the box must not (Enter picks rather than sends). */
  handleKeyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => boolean
  onBlur: () => void
  /** The text box's ARIA for the open list. */
  textBoxAria: {
    'aria-autocomplete': 'list'
    'aria-expanded': boolean
    'aria-controls': string | undefined
    'aria-activedescendant': string | undefined
  }
  menu: JSX.Element | null
  pickedChips: JSX.Element | null
}

export function useComposerReferencePicker({
  draft,
  setDraft,
  textBox,
  sessionId,
}: {
  draft: string
  setDraft: (text: string) => void
  textBox: RefObject<HTMLTextAreaElement | null>
  sessionId: string | null
}): ComposerReferencePicker {
  // Optional, as RefChip reads it: a composer drawn with no BridgeProvider
  // above it has no reference-store to ask.
  const config = useContext(BridgeContext)
  const fetchFunction = config?.fetch ?? null
  const referencesBasePath = config?.referencesBasePath ?? ''
  const available = fetchFunction !== null && referencesBasePath !== ''
  const types = useReferenceTypes()
  const listId = useId()

  const [active, setActive] = useState<ActiveQuery | null>(null)
  const [search, setSearch] = useState<SearchState | null>(null)
  const [highlighted, setHighlighted] = useState(0)
  const [picked, setPicked] = useState<ReferenceMentionCandidate[]>([])
  // Esc closes the list for the query it was open on; typing on in the same
  // query must not open it again, a new `#` does.
  const dismissedStart = useRef<number | null>(null)
  // After a pick, the text before the caret can read as a query again
  // (`#12 and prediction_000012 `); nothing opens until the person types.
  const quietUntilTyped = useRef(false)
  const caretAfterPick = useRef<number | null>(null)

  const track = (text: string, caret: number) => {
    if (!available || quietUntilTyped.current) {
      setActive(null)
      return
    }
    const found = activeReferenceMentionQuery(text, caret, COMPOSER_REFERENCE_TRIGGER)
    if (found === null || found.start !== dismissedStart.current) dismissedStart.current = null
    setActive(found !== null && found.start !== dismissedStart.current ? found : null)
  }

  // A picked record's chip belongs to the chat it was picked in.
  useEffect(() => {
    setPicked([])
    setActive(null)
  }, [sessionId])

  // The draft changed from outside the box too (a send empties it, a session
  // switch replaces it), so the open query is read again from the box itself;
  // a box without focus has no caret to type at.
  useLayoutEffect(() => {
    const box = textBox.current
    if (!box) return
    if (caretAfterPick.current !== null) {
      box.setSelectionRange(caretAfterPick.current, caretAfterPick.current)
      caretAfterPick.current = null
    }
    if (typeof document !== 'undefined' && document.activeElement !== box) {
      setActive(null)
      return
    }
    track(draft, box.selectionStart)
    // `track` reads only refs and props this effect already depends on.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [draft, available])

  const query = active?.query ?? ''
  const searchable = active !== null && referenceMentionQueryIsSearchable(query)
  useEffect(() => {
    if (!searchable || fetchFunction === null) {
      setSearch(null)
      return
    }
    const controller = new AbortController()
    const timer = setTimeout(() => {
      searchReferenceMentions(fetchFunction, referencesBasePath, query, controller.signal)
        .then(outcome => {
          setSearch({ query, candidates: outcome.candidates, problems: outcome.problems, failure: null })
          setHighlighted(0)
        })
        .catch((error: unknown) => {
          if (controller.signal.aborted) return
          setSearch({ query, candidates: [], problems: [], failure: error instanceof Error ? error.message : String(error) })
        })
    }, SEARCH_PAUSE_MILLISECONDS)
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [searchable, query, fetchFunction, referencesBasePath])

  const answered = search !== null && search.query === query ? search : null
  const candidates = answered?.candidates ?? []
  const open = searchable

  const pick = (candidate: ReferenceMentionCandidate) => {
    const box = textBox.current
    if (!active || !box) return
    const inserted = insertReferenceMention(draft, active.start, box.selectionStart, candidate.id)
    caretAfterPick.current = inserted.caret
    quietUntilTyped.current = true
    setActive(null)
    setPicked(current => [...current, candidate])
    setDraft(inserted.text)
    box.focus()
  }

  const close = () => {
    dismissedStart.current = active?.start ?? null
    setActive(null)
  }

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>): boolean => {
    if (!open) return false
    if (event.key === 'Escape') {
      event.preventDefault()
      close()
      return true
    }
    if (candidates.length === 0) return false
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      setHighlighted(index => (index + 1) % candidates.length)
      return true
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      setHighlighted(index => (index - 1 + candidates.length) % candidates.length)
      return true
    }
    if ((event.key === 'Enter' && !event.shiftKey) || event.key === 'Tab') {
      event.preventDefault()
      pick(candidates[Math.min(highlighted, candidates.length - 1)])
      return true
    }
    return false
  }

  const optionId = (index: number) => `${listId}-option-${index}`
  const menu = open ? (
    <div className="bc-reference-picker-anchor">
      <div className="bc-reference-picker" id={listId} role="listbox" aria-label="Records to mention">
        {answered === null && <div className="bc-reference-picker-note">Searching for “{query.trim()}”…</div>}
        {answered !== null && answered.failure === null && candidates.length === 0 && (
          <div className="bc-reference-picker-note">Nothing found for “{query.trim()}”</div>
        )}
        {candidates.map((candidate, index) => (
          <div
            key={`${candidate.type}/${candidate.id}`}
            id={optionId(index)}
            role="option"
            aria-selected={index === highlighted}
            className={`bc-reference-picker-option${index === highlighted ? ' bc-reference-picker-option-highlighted' : ''}`}
            onMouseDown={event => {
              // Keep focus in the box, so the pick lands at its caret.
              event.preventDefault()
              pick(candidate)
            }}
            onMouseEnter={() => setHighlighted(index)}
          >
            <span className="bc-reference-picker-glyph" aria-hidden>{types?.get(candidate.type)?.glyph ?? '🔗'}</span>
            <span className="bc-reference-picker-label">{candidate.label || candidate.id}</span>
            <span className="bc-reference-picker-type">{referenceTypeName(candidate.type)}</span>
            <span className="bc-reference-picker-id">{shownReferenceId(candidate.id)}</span>
          </div>
        ))}
        {answered?.failure && <div className="bc-reference-picker-problem">Could not search: {answered.failure}</div>}
        {answered?.problems.map(problem => (
          <div key={problem} className="bc-reference-picker-problem">Not searched — {problem}</div>
        ))}
      </div>
    </div>
  ) : null

  const shownPicks = referenceMentionsStillInDraft(picked, draft)
  const pickedChips = shownPicks.length > 0 ? (
    <div className="bc-composer-references" aria-label="Records this message names">
      {shownPicks.map(candidate => (
        <RefChip key={candidate.id} kind="uuid" refId={candidate.id} />
      ))}
    </div>
  ) : null

  return {
    available,
    onTextChanged: (text, caret) => {
      quietUntilTyped.current = false
      track(text, caret)
    },
    onCaretMoved: (text, caret) => track(text, caret),
    handleKeyDown,
    onBlur: () => setActive(null),
    textBoxAria: {
      'aria-autocomplete': 'list',
      'aria-expanded': open,
      'aria-controls': open ? listId : undefined,
      'aria-activedescendant': open && candidates.length > 0 ? optionId(Math.min(highlighted, candidates.length - 1)) : undefined,
    },
    menu,
    pickedChips,
  }
}
