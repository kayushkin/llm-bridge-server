// The chip of a note, todo, ranked entry or workspace, and the stickers of a
// todo (sheet 4 of the reference chip mockups) and a note (sheet 5).
//
// A pinned todo shows its title; its state and priority, the boards and
// columns it sits on, who it is assigned to and its age; its tags, the todo it
// is part of and its dates; and the opening of its body with Show all. A
// pinned note shows its state when it is not open, its tags, when it last
// changed and what it is part of; its outline (the section headings); and the
// opening of its body with Read in place. Rules in src/noteAndTodoStickers.ts.
//
// Everything but where a todo sits and who it is assigned to comes with
// reference-store's answer. Those two are read from the issues store when the
// sticker is pinned (`GET /cards/{id}/placements`, `GET /cards/{id}/assignments`),
// and only for this server's own todos: in a connected server's thread the
// todo is that server's, and this host's stores know nothing of it.
//
// The sheets' actions (Mark done, Move, Assign, Hold, Start agent; Read in
// place is here, Edit and Make todo from are not) wait on open question 4 of
// the reference chips note: whether a sticker's actions come with its rows.

import { useState, type JSX, type ReactNode } from 'react'
import type { NoteOrIssue, ResolvedRefMatch } from '@kayushkin/chat-core'
import type { CardAssignment } from '@kayushkin/kanban-store-types'
import { useBridgeConfig } from '../../context'
import {
  bodyOpening,
  noteOutline,
  noteStickerState,
  stickerAgeText,
  todoStickerState,
  type StickerState,
} from '../../noteAndTodoStickers'
import { referencePeekExcerpt, referenceTypeName, shownReferenceId } from '../../referenceChips'
import { noteOrTodoChipState } from '../../referenceChipStates'
import { todoRowPlacementText } from '../../todoReferenceRows'
import { tooltip } from '../../tooltip'
import { useStickerRead } from '../../useStickerRead'
import { formatUsd, idTail, RefChip, RefRow, timeAgo } from './RefChip'
import { ReferenceChip } from './ReferenceChip'
import { ReferenceChipIcon } from './ReferenceChipIcons'
import { useRefChipServer } from './refChipServer'
import { useTodoPlacements } from './TodoReferenceRows'

/** How many tags show before the rest fold behind "+N". */
const TAGS_SHOWN_FOLDED = 3

/** The picture of a note or todo. A todo shows whether it is held or done,
 *  since a parked or finished one is not work to pick up; deleted is said by
 *  the chip's state word. */
function noteOrTodoGlyph(item: NoteOrIssue): ReactNode {
  if (item.type === 'workspace') return '🧠'
  if (item.type === 'rank') return '🔢'
  if (item.type === 'note') return <ReferenceChipIcon name="note" />
  if (item.held_at) return <ReferenceChipIcon name="todo-held" />
  if (item.status === 'done') return <ReferenceChipIcon name="todo-done" />
  return <ReferenceChipIcon name="todo" />
}

/** The peek's one line of what changes about a note or todo. */
function noteOrTodoPeekStatus(item: NoteOrIssue): string {
  const parts = [item.held_at ? `${item.status}, held` : item.status]
  if (item.priority !== 0) parts.push(`P${item.priority}`)
  if (item.due_at) parts.push(`due ${timeAgo(item.due_at)}`)
  parts.push(`updated ${timeAgo(item.updated_at)}`)
  return parts.join(' · ')
}

/**
 * A note or todo, drawn from the record reference-store already handed back.
 * Its Open goes to the item's page, which reference-store names (`page_url`),
 * except in a connected server's thread, where that page is the other
 * server's.
 */
export function NoteOrTodoRefChip({
  refId,
  match,
  className,
}: {
  refId: string
  match: ResolvedRefMatch
  className?: string
}): JSX.Element {
  const server = useRefChipServer()
  const item = match.data as NoteOrIssue
  const pageHref = server ? '' : (match.page_url ?? '')
  const finished = item.status === 'done' || Boolean(item.deleted_at)
  return (
    <ReferenceChip
      refId={refId}
      kind={item.type}
      typeName={referenceTypeName(item.type)}
      glyph={noteOrTodoGlyph(item)}
      label={item.title || shownReferenceId(refId)}
      state={noteOrTodoChipState(item, Date.now())}
      appearance={finished ? 'finished' : 'record'}
      open={pageHref ? { href: pageHref } : null}
      className={className}
      peek={{ status: noteOrTodoPeekStatus(item), content: item.body ? referencePeekExcerpt(item.body) : undefined }}
    >
      {item.type === 'todo' ? (
        <TodoSticker item={item} readsThisServer={!server} />
      ) : item.type === 'note' ? (
        <NoteSticker item={item} />
      ) : (
        <NoteOrTodoRefPanel item={item} />
      )}
    </ReferenceChip>
  )
}

/** A sticker's state badge, in the tone of its state. The project sticker
 *  draws its stage with it too. */
export function StateBadge({ state }: { state: StickerState }): JSX.Element {
  return <span className={`ref-chip-sticker-badge ref-chip-sticker-state-${state.tone}`}>{state.text}</span>
}

/** Tags as printed labels, the first few shown and the rest behind "+N". */
function TagLabels({ tags }: { tags: readonly string[] }): JSX.Element {
  const [unfolded, setUnfolded] = useState(false)
  const shown = unfolded ? tags : tags.slice(0, TAGS_SHOWN_FOLDED)
  const folded = tags.length - shown.length
  return (
    <span className="ref-chip-sticker-tags">
      {shown.map((tag) => (
        <span key={tag} className="ref-chip-sticker-tag">
          {tag}
        </span>
      ))}
      {folded > 0 && (
        <button type="button" className="ref-chip-panel-btn" onClick={() => setUnfolded(true)} aria-label={`Show ${folded} more tags`}>
          +{folded}
        </button>
      )}
    </span>
  )
}

/** The item this one is part of, as a chip of its own. */
function PartOfRow({ parentId }: { parentId: string }): JSX.Element {
  return (
    <div className="ref-chip-panel-row">
      <span className="ref-chip-panel-label">Part of</span>
      <span className="ref-chip-panel-value ref-chip-sticker-chips">
        <RefChip kind="uuid" refId={parentId} />
      </span>
    </div>
  )
}

/**
 * The opening of the body as prose, and the whole body in place when asked.
 * The body came with the item, so showing it all costs no request.
 */
function BodyProse({ body, showAllWords }: { body: string; showAllWords: string }): JSX.Element | null {
  const [showAll, setShowAll] = useState(false)
  if (body.trim() === '') return null
  const opening = bodyOpening(body)
  if (showAll) {
    return (
      <>
        <div className="ref-chip-item-body">{body}</div>
        <div className="ref-chip-panel-actions">
          <button type="button" className="ref-chip-panel-btn" onClick={() => setShowAll(false)} aria-expanded>
            Show less
          </button>
        </div>
      </>
    )
  }
  return (
    <div className="ref-chip-sticker-prose ref-chip-sticker-body">
      {opening.text}
      {opening.more && (
        <>
          {' '}
          <button type="button" className="ref-chip-sticker-more" onClick={() => setShowAll(true)} aria-expanded={false}>
            {showAllWords}
          </button>
        </>
      )}
    </div>
  )
}

/** The rows a todo and a note share: when it is due and how it repeats. */
function DueAndScheduleRows({ item }: { item: NoteOrIssue }): JSX.Element {
  return (
    <>
      {item.due_at && <RefRow label="Due" value={timeAgo(item.due_at)} />}
      {/* The rule, not a second due date — `due_at` above stays the answer to
          "when next". Shown because a recurring item behaves quite differently
          from a one-off and nothing else on the chip would say so. */}
      {item.schedule?.rrule && (
        <RefRow
          label="Repeats"
          value={item.schedule.tzid ? `${item.schedule.rrule} (${item.schedule.tzid})` : item.schedule.rrule}
        />
      )}
      {item.schedule?.remind?.nag && <RefRow label="Nags" value={item.schedule.remind.nag} />}
    </>
  )
}

/** Who wrote it and when it last changed, for the sticker's foot. */
function footerText(item: NoteOrIssue, verb: string): string {
  const parts: string[] = []
  if (item.created_by !== '') parts.push(`${verb} by ${item.created_by}`)
  parts.push(`made ${new Date(item.created_at).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })}`)
  return parts.join(' · ')
}

function TodoSticker({ item, readsThisServer }: { item: NoteOrIssue; readsThisServer: boolean }): JSX.Element {
  const { fetch: fetchFn, issuesBasePath } = useBridgeConfig()
  const issuesStore = readsThisServer ? issuesBasePath : ''
  const placements = useTodoPlacements(fetchFn, issuesStore, item.id, issuesStore !== '')
  const assignmentsPath = issuesStore
    ? `${issuesStore}/cards/${encodeURIComponent(item.id)}/assignments`
    : ''
  const assignments = useStickerRead<CardAssignment[] | null>(assignmentsPath)
  const age = stickerAgeText(item.created_at, Date.now())

  return (
    <div className="ref-chip-sticker ref-chip-sticker-todo">
      <div className="ref-chip-sticker-name">{item.title || '(untitled)'}</div>
      <div className="ref-chip-sticker-facts">
        <StateBadge state={todoStickerState(item)} />
        {placements.state === 'loading' && <span className="ref-chip-sticker-placement">reading its boards…</span>}
        {placements.state === 'read' && (
          <span className="ref-chip-sticker-placement">{todoRowPlacementText(placements.placements)}</span>
        )}
        {placements.state === 'failed' && (
          <span className="ref-chip-panel-error">Couldn’t read its boards: {placements.error}</span>
        )}
        {assignmentsPath && <Assignees answer={assignments.answer} error={assignments.error} />}
        {age && (
          <span className="ref-chip-sticker-age" {...tooltip(`Made ${new Date(item.created_at).toLocaleString()}`)}>
            {age}
          </span>
        )}
      </div>
      {item.tags.length > 0 && (
        <div className="ref-chip-panel-row">
          <span className="ref-chip-panel-label">Tags</span>
          <span className="ref-chip-panel-value">
            <TagLabels tags={item.tags} />
          </span>
        </div>
      )}
      {item.parent_id && <PartOfRow parentId={item.parent_id} />}
      <DueAndScheduleRows item={item} />
      {item.hold_reason && <RefRow label="Held because" value={item.hold_reason} />}
      {item.auto_hold_at_usd !== undefined && <RefRow label="Spend ceiling" value={formatUsd(item.auto_hold_at_usd)} />}
      <BodyProse body={item.body} showAllWords="show all" />
      <div className="ref-chip-sticker-footer">
        {footerText(item, 'filed')} · updated {timeAgo(item.updated_at)}
      </div>
    </div>
  )
}

/** Who the todo is assigned to, each a principal chip, or "unassigned". */
function Assignees({ answer, error }: { answer: CardAssignment[] | null; error: string | null }): JSX.Element {
  if (error) return <span className="ref-chip-panel-error">Couldn’t read who it is assigned to: {error}</span>
  if (!answer) return <span className="ref-chip-sticker-assignees">reading who it is assigned to…</span>
  if (answer.length === 0) return <span className="ref-chip-sticker-assignees">unassigned</span>
  return (
    <span className="ref-chip-sticker-assignees ref-chip-sticker-chips">
      {answer.map((assignment) => (
        <RefChip key={assignment.principal_id} kind="registered" refId={assignment.principal_id} />
      ))}
    </span>
  )
}

function NoteSticker({ item }: { item: NoteOrIssue }): JSX.Element {
  const state = noteStickerState(item)
  const outline = noteOutline(item.body)
  return (
    <div className="ref-chip-sticker ref-chip-sticker-note">
      <div className="ref-chip-sticker-name">{item.title || '(untitled)'}</div>
      <div className="ref-chip-sticker-facts">
        {state && <StateBadge state={state} />}
        {item.tags.length > 0 && <TagLabels tags={item.tags} />}
        <span {...tooltip(new Date(item.updated_at).toLocaleString())}>updated {timeAgo(item.updated_at)}</span>
      </div>
      {item.parent_id && <PartOfRow parentId={item.parent_id} />}
      <DueAndScheduleRows item={item} />
      {outline.length > 0 && (
        <>
          <div className="ref-chip-sticker-section-label">Outline</div>
          <div className="ref-chip-sticker-outline">{outline.join(' · ')}</div>
        </>
      )}
      <BodyProse body={item.body} showAllWords="read in place" />
      <div className="ref-chip-sticker-footer">{footerText(item, 'written')}</div>
    </div>
  )
}

/** A ranked entry or a workspace: every field the item carries, as rows. */
function NoteOrTodoRefPanel({ item }: { item: NoteOrIssue }): JSX.Element {
  const [showBody, setShowBody] = useState(false)

  // Deleted and held are not statuses (the store keeps them as separate
  // stamps precisely so a restore can tell them apart), so they are badged
  // onto the status row rather than replacing its value.
  const statusBadge = item.deleted_at ? 'deleted' : item.held_at ? 'held' : undefined

  return (
    <>
      <div className="ref-chip-panel-title">{item.title || '(untitled)'}</div>

      <RefRow label="Type" value={item.type} />
      <RefRow label="Status" value={item.status} badge={statusBadge} />
      {item.priority !== 0 && <RefRow label="Priority" value={String(item.priority)} />}
      {item.tags.length > 0 && <RefRow label="Tags" value={item.tags.join(', ')} />}
      {item.list_id !== '' && <RefRow label="List" value={item.list_id} />}
      {item.parent_id && <RefRow label="Parent" value={idTail(item.parent_id, 12)} />}
      <DueAndScheduleRows item={item} />
      {item.hold_reason && <RefRow label="Held because" value={item.hold_reason} />}
      {item.auto_hold_at_usd !== undefined && <RefRow label="Spend ceiling" value={formatUsd(item.auto_hold_at_usd)} />}
      {item.links.length > 0 && <RefRow label="Links" value={String(item.links.length)} />}
      {item.created_by !== '' && <RefRow label="Created by" value={item.created_by} />}
      <RefRow label="Created" value={timeAgo(item.created_at)} />
      <RefRow label="Updated" value={timeAgo(item.updated_at)} />

      {/* The body arrived with the item — one GET returns the whole row — so
          this expands what is already in hand and costs no request. */}
      {item.body !== '' && (
        <>
          <div className="ref-chip-panel-actions">
            <button
              type="button"
              className="ref-chip-panel-btn"
              onClick={() => setShowBody((v) => !v)}
              aria-expanded={showBody}
            >
              {showBody ? 'Hide body' : 'Show full body'}
            </button>
          </div>
          {showBody && <div className="ref-chip-item-body">{item.body}</div>}
        </>
      )}
    </>
  )
}
