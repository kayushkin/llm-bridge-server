import { useRef, useState, type ReactNode } from 'react'
import CappedText from '../tools/CappedText'
import { tooltip } from '../../tooltip'
import type { NoticePart, SessionNotice } from '../../sessionNotices'
import type { WorkLine } from '../../transcriptRows'
import { LineIcon, type LineIconName } from './LineIcon'
import { RefChip } from './RefChip'
import { useBeforePaintEffect } from '../../useBeforePaintEffect'
import { formatHMS } from './bridgeAdapters'

type NoticeWorkLine = Extract<WorkLine, { kind: 'notice' }>

/** The agent's work ahead of an answer, in one box and in the order it came: what it
 *  reasoned and said, each tinted by its kind, the notices it was handed, and where its
 *  context was compacted. A notice or a compaction with no other work around it is
 *  drawn as the one line it is, with no box to open.
 *
 *  The box stands open while the reply is being written (`live`), with a "…", and folds
 *  away when the answer lands.
 *
 *  ⚠️ ONE element type, always `<details>`. This used to render a `<div>` while live and
 *  a `<details>` once settled, and swapping the element is what made an opened box snap
 *  shut: React cannot re-render a `<div>` into a `<details>`, so it unmounts one and
 *  mounts the other, and `open` is DOM state that dies with the node. Every flip of
 *  `live` therefore threw away the user's choice — which is the reported
 *  "I open the reasoning section and it resets when new things stream in".
 *
 *  `open` is set imperatively rather than passed as a prop, and that is the difference
 *  between a hint and a cage. Passing `open={live}` would make React own it: the box
 *  would spring back open on the next streamed token no matter how many times the user
 *  closed it, and slam shut the moment the turn ended. Setting it once on the transition
 *  INTO live opens it when reasoning starts and then leaves it alone — the user closes it
 *  and it stays closed, the turn ends and it stays as they left it.
 */
export function WorkLog({
  lines,
  live = false,
  onActivateSessionRef,
  drawMarkdown,
}: {
  lines: readonly WorkLine[]
  live?: boolean
  /** Opens a chat that a line names. */
  onActivateSessionRef: (kind: string, refId: string) => void
  /** How the page draws an agent's markdown, for the result a notice carries. */
  drawMarkdown: (text: string, writtenAt: string) => ReactNode
}) {
  const ref = useRef<HTMLDetailsElement>(null)
  const wasLive = useRef(false)
  // Whether the user has taken control of this box. Once they have, it is theirs: no
  // stream event, and no end of turn, moves it again. Before they do, it follows the
  // turn — open while there is something being said, shut once the answer is there.
  const userDecided = useRef(false)
  // ⚠️ Set while THIS component changes `open`, because assigning `el.open` fires a
  // `toggle` event exactly like a click does — the HTML spec makes no distinction. Without
  // this the first auto-open would mark the box as user-decided and the auto-collapse
  // below would never run again. The comment here previously claimed a programmatic
  // change fires nothing; it does.
  const changingOurselves = useRef(false)

  // Before the paint, or a chat opened while its agent works shows the box shut for a
  // frame and then thousands of pixels taller.
  useBeforePaintEffect(() => {
    const el = ref.current
    if (!el || userDecided.current) return
    // EDGES only, never every render. Re-asserting `open` on each streamed token is the
    // cage the prop version would have been — the box would spring back open however
    // many times it was closed.
    const next = live && !wasLive.current ? true : !live && wasLive.current ? false : null
    wasLive.current = live
    if (next === null || el.open === next) return
    changingOurselves.current = true
    el.open = next
  }, [live])

  const drawLine = (line: WorkLine) => {
    if (line.kind === 'notice') return <NoticeLine key={line.key} line={line} onActivateSessionRef={onActivateSessionRef} drawMarkdown={drawMarkdown} />
    if (line.kind === 'compaction') return <CompactionLine key={line.key} ts={line.ts} />
    return <div key={line.key} className={`bc-turns-step bc-turns-step-${line.kind}`}>{line.text}</div>
  }

  const [only] = lines
  if (lines.length === 1 && (only?.kind === 'compaction' || only?.kind === 'notice')) return drawLine(only)

  return (
    <details
      ref={ref}
      className={`bc-turns-aside${live ? ' bc-turns-aside-live' : ''}`}
      onToggle={(event) => {
        // A line inside this box opening is that line's own toggle.
        if (event.target !== event.currentTarget) return
        // Ours or theirs? Both arrive here identically, so the flag is the only way to
        // tell — and getting it wrong means the box either never auto-collapses or never
        // respects a click.
        if (changingOurselves.current) {
          changingOurselves.current = false
          return
        }
        userDecided.current = true
      }}
    >
      <summary>
        <WorkLogLabel lines={lines} />
        {live && <span className="bc-turns-aside-dots" aria-hidden>…</span>}
        <span className="bc-turns-aside-preview">{latestWords(lines)}</span>
      </summary>
      <div className="bc-turns-aside-lines">
        {linesByWriter(lines).map(({ sessionId, lines: written }) => sessionId === undefined ? written.map(drawLine) : (
          <div key={`by:${written[0]!.key}`} className="bc-turns-subagent-steps">
            <div className="bc-turns-subagent-name">
              Subagent <RefChip kind="session" refId={sessionId} onActivate={onActivateSessionRef} />
            </div>
            {written.map(drawLine)}
          </div>
        ))}
      </div>
    </details>
  )
}

/** The lines in order, cut wherever another subagent, or the chat's own agent, takes
 *  over. A subagent's stand under its name in a group of their own, so nobody has to
 *  look further up for whose words they are. */
function linesByWriter(lines: readonly WorkLine[]): { sessionId: string | undefined; lines: WorkLine[] }[] {
  const groups: { sessionId: string | undefined; lines: WorkLine[] }[] = []
  for (const line of lines) {
    const sessionId = 'writtenBySessionId' in line ? line.writtenBySessionId : undefined
    const last = groups.at(-1)
    if (last && last.sessionId === sessionId) last.lines.push(line)
    else groups.push({ sessionId, lines: [line] })
  }
  return groups
}

/** What a box holds: its kinds of step, in the two colors its steps are tinted with, how
 *  many there are, then a count of each other thing that happened. */
function WorkLogLabel({ lines }: { lines: readonly WorkLine[] }) {
  const reasoned = lines.some((line) => line.kind === 'reasoning')
  const narrated = lines.some((line) => line.kind === 'narration')
  const steps = lines.filter((line) => line.kind === 'reasoning' || line.kind === 'narration').length
  const notices = lines.flatMap((line) => (line.kind === 'notice' ? [line.notice] : []))
  const compactions = lines.filter((line) => line.kind === 'compaction').length
  const ended = (outcome: SessionNotice['outcome']) => notices.filter((notice) => notice.outcome === outcome && !notice.fromChat).length
  const messages = notices.filter((notice) => notice.fromChat)
  return (
    <>
      {steps > 0 && (
        <span className="bc-turns-aside-label">
          <span className="bc-turns-aside-kinds">
            {reasoned && <span className="bc-turns-step-word-reasoning">Reasoning</span>}
            {reasoned && narrated && ' + '}
            {narrated && <span className="bc-turns-step-word-narration">{reasoned ? 'narration' : 'Narration'}</span>}
            {steps > 1 && ' · '}
          </span>
          {steps > 1 && <span>{steps} steps</span>}
        </span>
      )}
      <Tally tone="succeeded" count={ended('succeeded')} word="finished" />
      <Tally tone="failed" count={ended('failed')} word="failed" />
      <Tally tone="stopped" count={ended('stopped')} word="stopped" />
      <Tally tone="message" count={messages.length} word={messages.length === 1 ? 'message' : 'messages'} detail={messages.map((notice) => notice.title).join(', ')} />
      <Tally tone="information" count={ended(null)} word={ended(null) === 1 ? 'notice' : 'notices'} />
      <Tally tone="compaction" count={compactions} word="compacted" detail={compactions === 1 ? 'Context compacted' : `Context compacted ${compactions} times`} />
    </>
  )
}

type Tone = 'succeeded' | 'failed' | 'stopped' | 'message' | 'information' | 'compaction'

const ICON_OF_TONE: Record<Tone, LineIconName> = {
  succeeded: 'check', failed: 'cross', stopped: 'stop', message: 'turns', information: 'information', compaction: 'compact',
}

function Tally({ tone, count, word, detail }: { tone: Tone; count: number; word: string; detail?: string }) {
  if (count === 0) return null
  return (
    <span className="bc-turns-tally" data-tone={tone} {...tooltip(detail ?? `${count} ${word}`)}>
      <LineIcon name={ICON_OF_TONE[tone]} small />
      {tone === 'compaction' && count === 1 ? null : count}
      <span className="bc-turns-tally-word"> {word}</span>
    </span>
  )
}

/** The last line the agent wrote, for a shut box to show, or the last notice's title
 *  when it wrote nothing. A subagent's words are not its. */
function latestWords(lines: readonly WorkLine[]): string {
  const step = lines.findLast((line) => (line.kind === 'reasoning' || line.kind === 'narration') && !line.writtenBySessionId)
  if (step && 'text' in step) return step.text.trim().split('\n').at(-1)!.trim()
  const notice = lines.findLast((line): line is NoticeWorkLine => line.kind === 'notice')
  return notice?.notice.title ?? ''
}

const TONE_IN_WORDS: Partial<Record<Tone, string>> = { succeeded: 'Finished', failed: 'Failed', stopped: 'Stopped' }

/** One notice: what ended or arrived, how, and when. It opens to the rest of what the
 *  agent was handed. The exact message, tags and all, is in the Raw view. */
function NoticeLine({ line, onActivateSessionRef, drawMarkdown }: {
  line: NoticeWorkLine
  onActivateSessionRef: (kind: string, refId: string) => void
  drawMarkdown: (text: string, writtenAt: string) => ReactNode
}) {
  const { notice, ts } = line
  const tone: Tone = notice.fromChat ? 'message' : notice.outcome ?? 'information'
  // An agent's result can be pages of markdown, so it is drawn once someone asks for it.
  const [opened, setOpened] = useState(false)
  const facts = notice.parts.filter((part): part is Extract<NoticePart, { kind: 'fact' }> => part.kind === 'fact')
  return (
    <details className="bc-turns-notice" data-tone={tone} onToggle={(event) => { if (event.currentTarget.open) setOpened(true) }}>
      <summary>
        <span className="bc-turns-notice-mark" role={TONE_IN_WORDS[tone] && 'img'} aria-label={TONE_IN_WORDS[tone]}>
          <LineIcon name={ICON_OF_TONE[tone]} small />
        </span>
        <span className="bc-turns-notice-what">
          {notice.session
            ? <>{notice.session.leadIn} <RefChip kind="session" refId={notice.session.id} onActivate={onActivateSessionRef} /></>
            : notice.title}
          {notice.ending && <> <span className="bc-turns-notice-ending">{notice.ending}</span></>}
        </span>
        <span className="bc-turns-ts">{formatHMS(ts)}</span>
      </summary>
      {opened && (
        <div className="bc-turns-notice-body">
          {notice.parts.map((part, index) => {
            if (part.kind === 'markdown') return <div key={index}>{drawMarkdown(part.text, ts)}</div>
            if (part.kind === 'code') return <CappedText key={index} className="bc-turns-notice-code" text={part.text} />
            if (part.kind === 'text') return <CappedText key={index} as="div" className="bc-turns-notice-text" text={part.text} />
            return null
          })}
          {facts.length > 0 && (
            <dl className="bc-turns-notice-facts">
              {facts.map((fact, index) => (
                <div key={index}>
                  <dt>{fact.label}</dt>
                  <dd>{fact.value}</dd>
                </div>
              ))}
            </dl>
          )}
        </div>
      )}
    </details>
  )
}

/** Where the harness dropped older context for a summary of it. */
export function CompactionLine({ ts }: { ts: string }) {
  return (
    <div className="bc-turns-marker bc-turns-marker-compact" role="separator">
      <span className="bc-turns-marker-line" aria-hidden />
      <LineIcon name="compact" small />
      <span className="bc-turns-marker-text">Context compacted</span>
      <span className="bc-turns-marker-ts">{formatHMS(ts)}</span>
      <span className="bc-turns-marker-line" aria-hidden />
    </div>
  )
}
