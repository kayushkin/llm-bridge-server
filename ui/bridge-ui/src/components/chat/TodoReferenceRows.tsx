// A list whose every item is one todo chip, drawn as rows (reference chips,
// sheet 6, "A list of todos becomes rows"). chat-core's `remarkRefChips`
// emits `todo-reference-list` with the list's members and, as its child, the
// list exactly as written.
//
// Each row keeps the todo's title chip, so hover still peeks and a click
// still pins, and adds what the sheet draws beside it: whether the todo is
// open, held or done, the boards and columns it sits on, its priority, its
// age, and a Mark done button that asks before it writes. "Show as text" puts
// the list back as written.
//
// The todo is reference-store's answer, the same lookup its chip makes (one
// batched request for the whole message); where it sits is the issues store's
// placements, with board and column names read from that store. The rules
// are src/todoReferenceRows.ts.

import { useContext, useEffect, useMemo, useState, type JSX, type ReactNode } from 'react'
import { useResolvedRef, type NoteOrIssue } from '@kayushkin/chat-core'
import { BridgeContext } from '../../context'
import { markCardDone } from '../../kanbanStoreClient'
import { referenceChipRunMembers } from '../../referenceChipRuns'
import {
  readTodoPlacementNames,
  todoOfMatches,
  todoRowAgeText,
  todoRowCanBeMarkedDone,
  todoRowPlacementText,
  todoRowPriorityText,
  todoRowStatus,
  type TodoPlacementName,
} from '../../todoReferenceRows'
import { tooltip } from '../../tooltip'
import type { FetchFn } from '../../types'
import { RefChip } from './RefChip'
import { ReferenceChipIcon } from './ReferenceChipIcons'
import { useRefChipServer } from './refChipServer'

/** What react-markdown passes for a `todo-reference-list` element: chat-core's
 *  properties and the list as written. */
export interface TodoReferenceListProps {
  /** The list's todos as JSON, `[{ refId, serverId? }]`, in order. */
  references?: string
  /** Whether the list was numbered, and its first number. */
  ordered?: boolean | string
  start?: number | string
  children?: ReactNode
  [key: string]: unknown
}

function numberedFrom(ordered: TodoReferenceListProps['ordered'], start: TodoReferenceListProps['start']): number | null {
  if (ordered !== true && ordered !== 'true') return null
  const first = Number(start ?? 1)
  return Number.isFinite(first) ? first : 1
}

export function TodoReferenceList({ references, ordered, start, children }: TodoReferenceListProps): JSX.Element {
  const members = useMemo(() => referenceChipRunMembers(references), [references])
  const server = useRefChipServer()
  const [shownAsText, setShownAsText] = useState(false)

  // Rows read this server's stores. A list in a connected server's thread, or
  // one naming a todo on another server, is that server's to read, so it is
  // drawn as written rather than asked of the wrong store.
  if (!members || members.length === 0 || server || members.some((member) => member.serverId)) {
    return <>{children}</>
  }

  if (shownAsText) {
    return (
      <div className="ref-todo-list" data-shown-as="text">
        {children}
        <button type="button" className="ref-todo-list-toggle" onClick={() => setShownAsText(false)}>
          Show as rows
        </button>
      </div>
    )
  }

  const firstNumber = numberedFrom(ordered, start)
  return (
    <div className="ref-todo-list" data-shown-as="rows">
      <ul className="ref-todo-rows" data-numbered={firstNumber === null ? undefined : 'true'}>
        {members.map((member, index) => (
          <TodoReferenceRow
            key={`${index}-${member.refId}`}
            refId={member.refId}
            number={firstNumber === null ? null : firstNumber + index}
          />
        ))}
      </ul>
      <button type="button" className="ref-todo-list-toggle" onClick={() => setShownAsText(true)}>
        Show as text
      </button>
    </div>
  )
}

function todoRowIcon(status: string): ReactNode {
  if (status === 'held') return <ReferenceChipIcon name="todo-held" />
  if (status === 'done') return <ReferenceChipIcon name="todo-done" />
  return <ReferenceChipIcon name="todo" />
}

export type PlacementState =
  | { state: 'unread' }
  | { state: 'loading' }
  | { state: 'read'; placements: TodoPlacementName[] }
  | { state: 'failed'; error: string }

/** Where the todo sits, read once the row knows the id is a todo. Nothing is
 *  read on a host with no issues store. */
export function useTodoPlacements(fetchFn: FetchFn | undefined, issuesBasePath: string, cardID: string, isTodo: boolean): PlacementState {
  const [placements, setPlacements] = useState<PlacementState>({ state: 'unread' })
  useEffect(() => {
    if (!fetchFn || issuesBasePath === '' || !isTodo) {
      setPlacements({ state: 'unread' })
      return
    }
    let live = true
    setPlacements({ state: 'loading' })
    void readTodoPlacementNames(fetchFn, issuesBasePath, cardID).then((answer) => {
      if (!live) return
      setPlacements(answer.ok ? { state: 'read', placements: answer.value } : { state: 'failed', error: answer.error })
    })
    return () => {
      live = false
    }
  }, [fetchFn, issuesBasePath, cardID, isTodo])
  return placements
}

function TodoReferenceRow({ refId, number }: { refId: string; number: number | null }): JSX.Element {
  // Optional: rows drawn with no BridgeProvider above them have no stores to
  // read where a todo sits or to write to, and say only what the lookup says.
  const config = useContext(BridgeContext)
  const fetchFn = config?.fetch
  const issuesBasePath = config?.issuesBasePath ?? ''
  const { data: matches } = useResolvedRef(refId)
  // The item as the Mark done write answered it. The lookup is cached for
  // half a minute, so after a write the row draws from the store's answer.
  const [written, setWritten] = useState<NoteOrIssue | null>(null)
  const item = written ?? todoOfMatches(matches)
  const placements = useTodoPlacements(fetchFn, issuesBasePath, refId, item !== null)

  const status = item ? todoRowStatus(item) : undefined
  const ageText = item ? todoRowAgeText(item.created_at, Date.now()) : ''
  const canMarkDone = Boolean(item && fetchFn && issuesBasePath !== '' && todoRowCanBeMarkedDone(item))
  const markDone = useMarkTodoDone(fetchFn, issuesBasePath, refId, setWritten)
  const name = item?.title || refId

  return (
    <li className="ref-todo-row" data-ref-id={refId} data-status={status}>
      {number !== null && <span className="ref-todo-row-number">{number}.</span>}
      <span className="ref-todo-row-icon" aria-hidden="true">
        {status && todoRowIcon(status)}
      </span>
      <span className="ref-todo-row-title">
        <RefChip kind="todo" refId={refId} />
      </span>
      <span className="ref-todo-row-board">
        {placements.state === 'loading' && <span className="ref-todo-row-muted">…</span>}
        {placements.state === 'read' && (
          <span className={placements.placements.length === 0 ? 'ref-todo-row-muted' : undefined}>
            {todoRowPlacementText(placements.placements)}
          </span>
        )}
        {placements.state === 'failed' && (
          <span className="ref-todo-row-failed" {...tooltip(placements.error)}>
            board couldn’t load
          </span>
        )}
      </span>
      <span className="ref-todo-row-state">
        {status === 'held' && (
          <span className="ref-todo-row-held" {...tooltip(item?.hold_reason || null)}>
            held
          </span>
        )}
      </span>
      <span className="ref-todo-row-priority">{item ? todoRowPriorityText(item.priority) : ''}</span>
      <span className="ref-todo-row-age" {...tooltip(item ? `Made ${new Date(item.created_at).toLocaleString()}` : null)}>
        {ageText}
      </span>
      <span className="ref-todo-row-action">
        {canMarkDone && !markDone.confirming && (
          <button
            type="button"
            className="ref-todo-row-done"
            aria-label={`Mark "${name}" done`}
            {...tooltip('Mark done')}
            onClick={markDone.ask}
          >
            ✓
          </button>
        )}
      </span>
      {canMarkDone && markDone.confirming && (
        <span className="ref-todo-row-confirm" role="group" aria-label={`Mark "${name}" done`}>
          <span className="ref-todo-row-confirm-question">Mark done?</span>
          <button type="button" className="ref-todo-row-confirm-yes" disabled={markDone.sending} onClick={markDone.confirm}>
            {markDone.sending ? 'Saving…' : 'Confirm'}
          </button>
          <button type="button" className="ref-todo-row-confirm-no" disabled={markDone.sending} onClick={markDone.cancel}>
            Cancel
          </button>
        </span>
      )}
      {markDone.refusal !== null && (
        <span className="ref-todo-row-refusal" role="alert">
          {markDone.refusal}
        </span>
      )}
    </li>
  )
}

/** ✓, then "Mark done?" with Confirm and Cancel, as every button that
 *  changes something asks first. A refusal is kept in the store's words, and
 *  the row stays as it was. */
function useMarkTodoDone(
  fetchFn: FetchFn | undefined,
  issuesBasePath: string,
  refId: string,
  onDone: (item: NoteOrIssue) => void,
) {
  const [confirming, setConfirming] = useState(false)
  const [sending, setSending] = useState(false)
  const [refusal, setRefusal] = useState<string | null>(null)
  return {
    confirming,
    sending,
    refusal,
    ask: () => {
      setRefusal(null)
      setConfirming(true)
    },
    cancel: () => {
      setConfirming(false)
      setRefusal(null)
    },
    confirm: () => {
      if (!fetchFn) return
      setSending(true)
      setRefusal(null)
      void markCardDone(fetchFn, issuesBasePath, refId).then((answer) => {
        setSending(false)
        if (!answer.ok) {
          setRefusal(answer.error)
          return
        }
        setConfirming(false)
        onDone(answer.value)
      })
    },
  }
}
