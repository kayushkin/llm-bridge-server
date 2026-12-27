// The rows of the chat's Turns transcript: which of a session's items stand as rows
// of their own, which join one agent row, and the React key each row is drawn under.
//
// The keys are the reason this is a module with a test. The transcript is a virtua
// list, whose items are absolutely positioned, and React matches a list's old and new
// children by key. When two rows share a key and the list's rows are next replaced —
// a session switch does that — React keeps the first of the two in the page for good:
// it stays at its old offset, drawn over the rows of whatever session is opened next,
// until the page is reloaded. A production build gives no warning. So every key
// `transcriptRows` returns is different from every other, whatever order the entries
// arrive in.

import { SESSION_HANDED_OFF_SUBTYPE, type Entry, type SessionAction, type SessionFile, type SessionRunChange } from '@kayushkin/chat-core'
import type { BridgeBrief } from './bridgeBrief'
import { attachmentFooter } from './sessionFileAttachments'

/** One rendered row derived from a turn's CONTENT (not from turn.role). A chat-core turn
 *  is opened by the user prompt (turn.role === 'user') but carries the assistant's whole
 *  reply, so a single turn yields a user item, a separate assistant item, and any compact
 *  markers — exactly like bridge-ui's rowsToTurns emits a `user` item for the prompt and a
 *  distinct `assistant` item for the turn's assistant content. */
export type RenderItem =
  | {
      kind: 'user'
      key: string
      ts: string
      text: string
      attachments?: SessionFile[]
      entryIds: string[]
      /** Set on a message the server held while it waited to restart, drawn from
       *  its `message_held_for_restart` event until the message is sent. Absent
       *  `failedBecause` means it is still waiting. */
      held?: { failedBecause?: string }
      /** Set when a service, not the person, wrote the message: a bridge brief
       *  (llm-bridge msg.BridgeBrief), drawn as a card. */
      brief?: BridgeBrief
      /** Who wrote it, as the row's label (`userActorLabel`). */
      actor: string
    }
  | { kind: 'marker'; key: string; ts: string }
  /** The server put back a conversation the harness no longer had on disk, from its
   *  archive or rebuilt from the session log; `text` says which, and what was lost. */
  | { kind: 'conversationRestored'; key: string; ts: string; text: string }
  /** What the session runs on changed (a handoff, another model), a handoff failed, or
   *  the session was forked. `text` is the server's own sentence. */
  | RunChangeItem
  /** A HIDDEN harness task-notification that opened this turn. Not a user row —
   *  the reader never wrote it — but the span renderer surfaces it as a
   *  formatted, auto-collapsed chip at the seam it explains. */
  | { kind: 'notification'; key: string; ts: string; text: string }
  /** A file shared into the session. One the user shared stands as its own row, on
   *  the user's side; one the agent shared sits in the agent's reply. */
  | { kind: 'file'; key: string; ts: string; file: SessionFile; sharedByAgent: boolean; actor: string }
  /** A session action: the button where the agent offered it, and a line for each
   *  later step of its run. */
  | { kind: 'action'; key: string; ts: string; action: SessionAction }
  | {
      kind: 'assistant'
      key: string
      ts: string
      prose: string
      narration: string
      thinking: string
      errors: Entry[]
      usage?: Entry['usage']
      /** How many narration MESSAGES fed the narration dropdown — its "N steps"
       *  label. Presentation metadata only; the classification stays per message. */
      narrationCount?: number
      /** Every entry that fed this item, so the sources badge can state which
       *  sources reported the content actually on screen. */
      entryIds: string[]
    }

export interface RunChangeItem {
  kind: 'runChange'
  key: string
  ts: string
  subtype: string
  change?: SessionRunChange
  text: string
}

/** One TURN's worth of a span: the hidden notification that opened it (when one
 *  did), and its assistant/marker items in order. */
export interface SpanSegment {
  turnId: string
  notification: string | null
  ts: string
  items: RenderItem[]
}

type AssistantItem = Extract<RenderItem, { kind: 'assistant' }>

/** Group after placing file cards and action buttons. Draw each group at its
 *  first step and follow the last step for live updates. Leave prose in its
 *  original item so grouping never remounts the file mentions inside it. */
export function adjacentNarrationGroups(visibleSegments: readonly SpanSegment[]) {
  type Group = { text: string; count: number; last: AssistantItem }
  const groups = new Map<AssistantItem, Group>()
  let current: Group | undefined
  for (const segment of visibleSegments) {
    if (segment.notification) current = undefined
    for (const item of segment.items) {
      if (item.kind !== 'assistant') {
        current = undefined
        continue
      }
      // Thinking appears before narration, prose and errors after it.
      if (item.thinking) current = undefined
      if (item.narration) {
        if (!current) {
          current = { text: '', count: 0, last: item }
          groups.set(item, current)
        }
        if (current.text) current.text += '\n\n'
        current.text += item.narration
        current.count += item.narrationCount ?? 1
        current.last = item
      }
      if (item.prose || item.errors.length) current = undefined
    }
  }
  return groups
}

/** The assistant items written since the reply last gave an answer or an error, the
 *  newest item always among them. While the reply streams, their reasoning and
 *  narration boxes stand open together, so a box the reader is in does not shut
 *  when a box of the other kind begins below it. */
export function itemsSinceLastAnswer(items: readonly RenderItem[]): ReadonlySet<RenderItem> {
  const unanswered = new Set<RenderItem>()
  for (let i = items.length - 1; i >= 0; i--) {
    const item = items[i]!
    if (item.kind !== 'assistant') continue
    if (unanswered.size > 0 && (item.prose || item.errors.length > 0)) break
    unanswered.add(item)
  }
  return unanswered
}

/** One turn's items, in the order its entries arrived. */
export interface TurnItems {
  turnId: string
  items: readonly RenderItem[]
}

/** One row of the Turns transcript, with the React key it is drawn under. */
export type TranscriptRow =
  /** A message a person or a service wrote. */
  | { kind: 'user'; key: string; item: Extract<RenderItem, { kind: 'user' }> }
  /** A file a person shared. */
  | { kind: 'file'; key: string; item: Extract<RenderItem, { kind: 'file' }> }
  /** What the session runs on changed, or it was forked, between two replies. */
  | { kind: 'runChange'; key: string; item: RunChangeItem }
  /** The agent's reply, across every turn it ran before a person next wrote. */
  | { kind: 'span'; key: string; segments: SpanSegment[]; streaming: boolean }

/** A share can land in the preceding turn, or even on an older page.
 *  Place it after assembling rows so a person's upload still ends an agent
 *  reply. Match only the exact copy path the server gave this session.
 *  Keep unmatched text and independent file rows intact. */
export function placeUserAttachments(rows: TranscriptRow[], sessionId: string | null, listed: readonly SessionFile[] = []) {
  const uploads = new Map<string, SessionFile>()
  const remember = (file: SessionFile) => {
    if (file.session_id === sessionId && file.shared_by === 'user' && file.path) uploads.set(file.path, file)
  }
  for (const file of listed) remember(file)
  for (const row of rows) if (row.kind === 'file') remember(row.item.file)

  let needsFiles = false
  const placed = new Set<string>()
  const linked = rows.map(row => {
    if (row.kind !== 'user' || row.item.brief) return row
    const footer = attachmentFooter(row.item.text)
    if (!footer) return row
    const attachments = new Map<string, SessionFile>()
    for (const path of footer.paths) {
      const file = uploads.get(path)
      if (!file) {
        needsFiles = true
        return row
      }
      attachments.set(file.file_id, file)
    }
    for (const id of attachments.keys()) placed.add(id)
    return { ...row, item: { ...row.item, text: footer.text, attachments: [...attachments.values()] } }
  })
  return {
    rows: linked.filter(row => row.kind !== 'file' || !placed.has(row.item.file.file_id)),
    needsFiles,
  }
}

/** The transcript's rows, in order, from each turn's items.
 *
 *  SPAN assembly. A turn opened by a HIDDEN task-notification (or by no user
 *  message at all — a wire fragment) CONTINUES the previous span: the model
 *  yielded, a background task finished, the harness re-prompted it. The whole
 *  span is ONE row (owner: "they are still 5 separate messages" — they must not
 *  be): one header, then each segment in order — its notification as a
 *  formatted auto-collapsed chip at the seam it explains, narration collapsed,
 *  its answer at full prose weight. A bridge report (a button's outcome, a
 *  deploy's) opens a segment the same way. A person's message or file always
 *  ends the span.
 *
 *  `streaming` says the session is producing output now; the span that holds
 *  the last turn's last assistant item is the one marked streaming.
 *
 *  A span's key is `span:<turn id>`, from the turn its first segment is in, so the
 *  key never changes while the span grows. One turn can begin more than one span: a
 *  person's file or message that lands in the middle of a turn ends the span before
 *  it, and what the agent writes next in that turn begins another. An event with no
 *  turn id joins the turn that is running, so pasting a picture while the agent
 *  works does exactly that. The second span a turn begins is keyed
 *  `span:<turn id>:2`, the third `:3`.
 *
 *  A run change is a row of its own and ends the span, so the replies on its two
 *  sides are two rows, each under the harness that wrote it (`harnessOfSpans`). One
 *  that lands while the agent still writes the turn — another model picked mid-turn,
 *  a fork — stays inside the reply instead. A handoff never does: the server hands a
 *  session off only between turns.
 *
 *  A person's message or file is keyed by its entry's id. Every key goes through
 *  `unusedKey`, so an entry listed twice is two rows with two keys, never two rows
 *  with one. */
export function transcriptRows(turns: readonly TurnItems[], streaming: boolean): TranscriptRow[] {
  const rows: TranscriptRow[] = []
  const timesKeyWasAskedFor = new Map<string, number>()
  /** `key` the first time it is asked for, then `key:2`, `key:3`. */
  const unusedKey = (key: string): string => {
    const times = (timesKeyWasAskedFor.get(key) ?? 0) + 1
    timesKeyWasAskedFor.set(key, times)
    return times === 1 ? key : `${key}:${times}`
  }
  let span: SpanSegment[] = []
  let spanStreaming = false
  const flushSpan = () => {
    if (span.length === 0) return
    rows.push({ kind: 'span', key: unusedKey(`span:${span[0]!.turnId}`), segments: span, streaming: spanStreaming })
    span = []
    spanStreaming = false
  }

  const lastTurnIndex = turns.length - 1
  turns.forEach(({ turnId, items }, turnIndex) => {
    let lastAssistantItem: RenderItem | null = null
    for (let i = items.length - 1; i >= 0; i--) {
      if (items[i]!.kind === 'assistant') { lastAssistantItem = items[i]!; break }
    }

    // Does this turn CONTINUE the span? Opened by a notification, or by
    // nothing at all. A real user opener breaks it below, item by item.
    const opener = items.find((item) => item.kind === 'user' || item.kind === 'notification')
    if (turnIndex === 0 || (opener && opener.kind === 'user')) flushSpan()

    let segment: SpanSegment | null = null
    for (const [index, item] of items.entries()) {
      if (item.kind === 'runChange' && (item.subtype === SESSION_HANDED_OFF_SUBTYPE || !agentWritesOn(items, index))) {
        flushSpan()
        segment = null
        rows.push({ kind: 'runChange', key: unusedKey(item.key), item })
        continue
      }
      if (item.kind === 'user') {
        flushSpan()
        segment = null
        rows.push({ kind: 'user', key: unusedKey(item.key), item })
        continue
      }
      if (item.kind === 'file' && !item.sharedByAgent) {
        flushSpan()
        segment = null
        rows.push({ kind: 'file', key: unusedKey(item.key), item })
        continue
      }
      if (item.kind === 'notification') {
        segment = { turnId, notification: item.text, ts: item.ts, items: [] }
        span.push(segment)
        continue
      }
      if (!segment) {
        segment = { turnId, notification: null, ts: item.ts, items: [] }
        span.push(segment)
      }
      segment.items.push(item)
      if (item.kind === 'assistant' && streaming && turnIndex === lastTurnIndex && item === lastAssistantItem) {
        spanStreaming = true
      }
    }
  })
  flushSpan()
  return rows
}

/** Whether the agent wrote more of this turn after the item at `index`, before a person
 *  or a notification came next. */
function agentWritesOn(items: readonly RenderItem[], index: number): boolean {
  for (const item of items.slice(index + 1)) {
    if (item.kind === 'assistant') return true
    if (item.kind === 'user' || item.kind === 'notification') return false
  }
  return false
}

/** The harness that wrote each reply, by the span's key, where a handoff among the rows
 *  says which: what the session ran on before the next one, and after the last. A span is
 *  missing when no handoff is loaded, and the session's own harness then wrote it all. */
export function harnessOfSpans(rows: readonly TranscriptRow[]): Map<string, string> {
  const harnesses = new Map<string, string>()
  let spansSinceHandoff: string[] = []
  let harness: string | undefined
  for (const row of rows) {
    if (row.kind === 'span') {
      spansSinceHandoff.push(row.key)
      if (harness !== undefined) harnesses.set(row.key, harness)
      continue
    }
    if (row.kind !== 'runChange' || row.item.subtype !== SESSION_HANDED_OFF_SUBTYPE || !row.item.change) continue
    for (const key of spansSinceHandoff) harnesses.set(key, row.item.change.from.harness)
    spansSinceHandoff = []
    harness = row.item.change.to.harness
  }
  return harnesses
}
