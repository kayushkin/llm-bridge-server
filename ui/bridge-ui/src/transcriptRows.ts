// The rows of the chat's Turns transcript: which of a session's items stand as rows
// of their own, which join one agent row, and the React key each row is drawn under.
//
// The keys are the reason this is a module with a test. React matches a list's old and
// new children by key. When two rows share a key and the rows are next replaced, React
// keeps the first of the two in the page for good, among rows it does not belong to,
// until the page is reloaded; a production build gives no warning. `transcriptWindow.ts`
// also finds the rows it drew last time by their keys. So every key
// `transcriptRows` returns is different from every other, whatever order the entries
// arrive in.

import { SESSION_HANDED_OFF_SUBTYPE, type Entry, type SessionAction, type SessionFile, type SessionRunChange } from '@kayushkin/chat-core'
import type { BridgeBrief } from './bridgeBrief'
import { attachmentFooter, mayDrawAsImage } from './sessionFileAttachments'
import type { SessionNotice } from './sessionNotices'

/** One message's worth of the work ahead of an answer: what the agent reasoned, or what
 *  it said before it used a tool. */
export interface WorkStep {
  kind: 'reasoning' | 'narration'
  text: string
  /** The session of the subagent whose words these are, when they are not the chat's
   *  own agent's (chat-core's `Entry.workOfSessionId`). */
  writtenBySessionId?: string
}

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
      /** The chat whose agent wrote it, when one did: the row then names that
       *  chat with its chip and is not drawn as the reader's own words. */
      writtenBySessionId?: string
    }
  | { kind: 'marker'; key: string; ts: string }
  /** The server put back a conversation the harness no longer had on disk, from its
   *  archive or rebuilt from the session log; `text` says which, and what was lost. */
  | { kind: 'conversationRestored'; key: string; ts: string; text: string }
  /** What the session runs on changed (a handoff, another model), a handoff failed, or
   *  the session was forked. `text` is the server's own sentence. */
  | RunChangeItem
  /** A notice that opened this turn: a background task ended, a report from the
   *  server, a message from another chat. Not a user row, since no person wrote it;
   *  the reply draws it as a line of its work, at the seam it explains. */
  | { kind: 'notice'; key: string; ts: string; notice: SessionNotice }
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
      /** The work written before `prose`, in the order it came. */
      steps: WorkStep[]
      prose: string
      errors: Entry[]
      usage?: Entry['usage']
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

/** One TURN's worth of a span: the notice that opened it (when one did), and its
 *  assistant/marker items in order. */
export interface SpanSegment {
  turnId: string
  notice: SessionNotice | null
  ts: string
  items: RenderItem[]
}

type AssistantItem = Extract<RenderItem, { kind: 'assistant' }>

/** One line of the work ahead of an answer: what the agent reasoned or said, a notice
 *  it was handed, or a compaction of its context. */
export type WorkLine =
  | (WorkStep & { key: string })
  | { kind: 'notice'; key: string; ts: string; notice: SessionNotice }
  | { kind: 'compaction'; key: string; ts: string }

/** What one agent reply draws, top to bottom. */
export type ReplyBlock =
  /** All the work between two answers. `lastWriter` is the item that wrote its newest
   *  step, or null while it holds none. */
  | { kind: 'work'; key: string; lines: WorkLine[]; lastWriter: AssistantItem | null }
  /** An answer, and the errors its message ended with. */
  | { kind: 'answer'; key: string; item: AssistantItem }
  /** Two or more images shared back to back, drawn as one grid. */
  | { kind: 'imageGroup'; key: string; files: SessionFile[] }
  /** Anything else that stands alone: a file, a button, a run change, a restored
   *  conversation. */
  | { kind: 'item'; key: string; item: Extract<RenderItem, { kind: 'file' | 'action' | 'runChange' | 'conversationRestored' }> }

/** The blocks of a reply, from its segments once the file cards and buttons that an
 *  answer already draws are out.
 *
 *  The work between two answers is ONE block, whatever it is made of. Reasoning and
 *  narration alternate at nearly every step, a long job is compacted several times, and
 *  a background task ends every few minutes; a row for each put sixteen of them ahead
 *  of one answer.
 *
 *  `foldsIntoWork` says whether an answer reads as a status line, given whether
 *  anything came after its segment. One that does joins the work around it.
 *
 *  Each block's key comes from its first line or item, so an answer keeps its element,
 *  and the file mentions inside it, however the work around it is regrouped. */
export function replyBlocks(
  segments: readonly SpanSegment[],
  foldsIntoWork: (item: AssistantItem, inLastSegment: boolean) => boolean,
): ReplyBlock[] {
  const blocks: ReplyBlock[] = []
  let work: Extract<ReplyBlock, { kind: 'work' }> | null = null
  const addLine = (line: WorkLine, writer?: AssistantItem) => {
    if (!work) {
      work = { kind: 'work', key: `work:${line.key}`, lines: [], lastWriter: null }
      blocks.push(work)
    }
    work.lines.push(line)
    if (writer) work.lastWriter = writer
  }
  const addBlock = (block: ReplyBlock) => {
    blocks.push(block)
    work = null
  }

  segments.forEach((segment, index) => {
    // A message can be in two turns, so its key alone does not name one place.
    const place = `${segment.turnId}:${index}`
    if (segment.notice) addLine({ kind: 'notice', key: `${place}:notice`, ts: segment.ts, notice: segment.notice })
    for (const item of segment.items) {
      const key = `${place}:${item.key}`
      if (item.kind === 'marker') addLine({ kind: 'compaction', key, ts: item.ts })
      else if (item.kind === 'assistant') {
        item.steps.forEach((step, n) => addLine({ ...step, key: `${key}:${n}` }, item))
        if (item.prose && item.errors.length === 0 && foldsIntoWork(item, index === segments.length - 1)) {
          addLine({ kind: 'narration', text: item.prose.trim(), key }, item)
        } else if (item.prose || item.errors.length > 0) addBlock({ kind: 'answer', key, item })
      } else if (item.kind === 'file') {
        const previous = blocks[blocks.length - 1]
        const besideAnImage = mayDrawAsImage(item.file.media_type) && previous && previous.key.startsWith(`${place}:`)
        if (besideAnImage && previous.kind === 'imageGroup') previous.files.push(item.file)
        else if (besideAnImage && previous.kind === 'item' && previous.item.kind === 'file' && mayDrawAsImage(previous.item.file.media_type)) {
          blocks[blocks.length - 1] = { kind: 'imageGroup', key: previous.key, files: [previous.item.file, item.file] }
        } else addBlock({ kind: 'item', key, item })
      } else if (item.kind === 'action' || item.kind === 'runChange' || item.kind === 'conversationRestored') {
        addBlock({ kind: 'item', key, item })
      }
    }
  })
  return blocks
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
 *  SPAN assembly. A turn opened by a NOTICE (or by no user message at all — a
 *  wire fragment) CONTINUES the previous span: the model yielded, a background
 *  task finished, the harness re-prompted it. The whole span is ONE row (owner:
 *  "they are still 5 separate messages" — they must not be): one header, then
 *  its blocks in order (`replyBlocks`), the work between two answers folded and
 *  each answer at full prose weight. A bridge report (a button's outcome, a
 *  deploy's) opens a segment the same way, and so does a message from another
 *  chat. A person's message or file always ends the span.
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

    // Does this turn CONTINUE the span? Opened by a notice, or by
    // nothing at all. A real user opener breaks it below, item by item.
    const opener = items.find((item) => item.kind === 'user' || item.kind === 'notice')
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
      if (item.kind === 'notice') {
        segment = { turnId, notice: item.notice, ts: item.ts, items: [] }
        span.push(segment)
        continue
      }
      if (!segment) {
        segment = { turnId, notice: null, ts: item.ts, items: [] }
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
 *  or a notice came next. */
function agentWritesOn(items: readonly RenderItem[], index: number): boolean {
  for (const item of items.slice(index + 1)) {
    if (item.kind === 'assistant') return true
    if (item.kind === 'user' || item.kind === 'notice') return false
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
