// Reads a notice: a message the person did not write, though it arrives as a
// user_message because that is the only way to start the agent's turn. There are three:
//
//   <task-notification>…</task-notification>          Claude Code: a background task ended
//   <bridge-report kind="…">…</bridge-report>         llm-bridge (msg.WrapBridgeReport): how a
//                                                     button, a deploy or a subscription ended, a
//                                                     restart, or what a handoff left unsaid
//   <cross-session-message from-name="…">…</…>        Claude Code: another chat wrote to this one
//
// Before 2026-10-21 the server and deploy-gate wrote their reports untagged, starting
// `[session action] `, `[deploy-gate] ` or `[llm-bridge] `. Old chats still hold them.

import type { Entry } from '@kayushkin/chat-core'
import { formatDuration } from './utils'

export type NoticeOutcome = 'succeeded' | 'failed' | 'stopped'

export interface SessionNotice {
  /** What the notice is about, without the words every notice of its kind repeats. */
  title: string
  /** How it ended. Null when the notice does not say, or reports nothing that ends. */
  outcome: NoticeOutcome | null
  /** The notice's own words for how it ended, when they say more than the outcome. */
  ending: string | null
  /** The chat that wrote it, when it is a message from another chat. */
  fromChat: string | null
  /** A chat the notice is from or for, drawn as its chip after `leadIn`. The two stand
   *  in for the title, which names that chat in words or not at all. */
  session?: { id: string; leadIn: string }
  /** The rest of it, in the order it came. */
  parts: NoticePart[]
}

export type NoticePart =
  /** An agent this chat started wrote it, so it is markdown. */
  | { kind: 'markdown'; text: string }
  /** Drawn as it is written: a report, or another chat's words. */
  | { kind: 'text'; text: string }
  /** What a report quotes between code fences: a log, a record. */
  | { kind: 'code'; text: string }
  | { kind: 'fact'; label: string; value: string }

const TASK = /^<task-notification>([\s\S]*)<\/task-notification>$/
const REPORT = /^<bridge-report kind="([a-z-]+)">([\s\S]*)<\/bridge-report>$/
const MESSAGE = /^<cross-session-message((?: [a-z-]+="[^"]*")*)>([\s\S]*)<\/cross-session-message>$/
const REPORT_SENDER = /^\[(?:session action|deploy-gate|llm-bridge)\] /

/** The notice an entry is, or null when a person or another chat's agent wrote it to
 *  this one: what `parseSessionNotice` reads from its words, what the harness wrote
 *  itself, and a message to a subagent that was stored here instead of with it. */
export function noticeOfUserEntry(entry: Pick<Entry, 'text' | 'writtenByHarness' | 'workOfSessionId' | 'senderSessionId'>): SessionNotice | null {
  const text = entry.text ?? ''
  const parsed = parseSessionNotice(text)
  const subagent = entry.workOfSessionId
  const notice = parsed ?? (entry.writtenByHarness || subagent ? plainNotice(entry.writtenByHarness ? `Harness note: ${firstWords(text)}` : 'Message to a subagent', text) : null)
  if (!notice) return null
  if (subagent) return { ...notice, session: { id: subagent, leadIn: parsed ? `${parsed.title}, in` : entry.writtenByHarness ? 'Harness note to' : 'Message to' } }
  if (notice.fromChat && entry.senderSessionId) return { ...notice, session: { id: entry.senderSessionId, leadIn: 'Message from' } }
  return notice
}

function plainNotice(title: string, text: string): SessionNotice {
  return { title, outcome: null, ending: null, fromChat: null, parts: [{ kind: 'text', text: text.trim() }] }
}

/** The start of a text, for a one-line title: its first line, cut between words. */
function firstWords(text: string): string {
  const line = text.trim().split('\n', 1)[0]!
  return line.length <= 90 ? line : `${line.slice(0, 90).replace(/\s+\S*$/, '')}…`
}

/** The notice a message is, or null when a person wrote it. Anchored at both ends, so
 *  a prompt that quotes a notice is still the person's own message. */
export function parseSessionNotice(message: string): SessionNotice | null {
  const text = message.trim()
  const task = TASK.exec(text)
  if (task) return readTask(task[1]!)
  const report = REPORT.exec(text)
  if (report) return readReport(report[2]!.trim(), report[1]!)
  if (REPORT_SENDER.test(text)) return readReport(text, null)
  const fromChat = MESSAGE.exec(text)
  if (fromChat) {
    const name = / from-name="([^"]+)"/.exec(fromChat[1]!)?.[1] ?? 'another chat'
    return { title: `Message from ${name}`, outcome: null, ending: null, fromChat: name, parts: [{ kind: 'text', text: fromChat[2]!.trim() }] }
  }
  return null
}

const OUTCOME_OF_TASK_STATUS: Record<string, NoticeOutcome> = {
  completed: 'succeeded', failed: 'failed', killed: 'stopped', stopped: 'stopped',
}

/** Endings that say no more than the check mark beside them. */
const PLAIN_SUCCESS = /^(?:completed(?: \(exit code 0\))?|finished|succeeded)$/

function readTask(body: string): SessionNotice {
  const parts: NoticePart[] = []
  // An agent's result can hold any text, tags included, so it comes out first and whole.
  const result = /<result>([\s\S]*)<\/result>/.exec(body)
  if (result?.[1]!.trim()) parts.push({ kind: 'markdown', text: result[1]!.trim() })
  let summary = ''
  let outcome: NoticeOutcome | null = null
  const facts: NoticePart[] = []
  for (const [, tag, inner] of (result ? body.replace(result[0], '') : body).matchAll(/<([a-z][a-z-]*)>([\s\S]*?)<\/\1>/g)) {
    const value = inner!.trim()
    if (!value) continue
    if (tag === 'summary') summary = value
    else if (tag === 'status') outcome = OUTCOME_OF_TASK_STATUS[value] ?? null
    else if (tag === 'note') parts.push({ kind: 'text', text: value })
    else if (tag === 'tool-use-id') continue // names a call no page can open
    else facts.push({ kind: 'fact', label: words(tag!), value: tag === 'usage' ? usageInWords(value) : value })
  }
  const named = /^(?:Background command|Agent) "([\s\S]+)" ([^"]+)$/.exec(summary)
  const ending = named?.[2] ?? null
  return {
    title: named?.[1] ?? (summary || withoutTags(body)),
    outcome,
    ending: ending && outcome === 'succeeded' && PLAIN_SUCCESS.test(ending) ? null : ending,
    fromChat: null,
    parts: [...parts, ...facts],
  }
}

/** `<subagent_tokens>45210</subagent_tokens><tool_uses>12</tool_uses>` as
 *  "45,210 subagent tokens · 12 tool uses". */
function usageInWords(usage: string): string {
  const figures = [...usage.matchAll(/<([a-z_]+)>([^<]*)<\/\1>/g)].map(([, name, value]) => {
    const amount = Number(value)
    if (name === 'duration_ms' && Number.isFinite(amount)) return formatDuration(amount)
    return `${Number.isFinite(amount) ? amount.toLocaleString('en-US') : value} ${words(name!).toLowerCase()}`
  })
  return figures.length > 0 ? figures.join(' · ') : usage
}

/** The sentences the server and deploy-gate open their reports with. */
function readReport(text: string, reportKind: string | null): SessionNotice {
  const body = text.replace(REPORT_SENDER, '')
  const notice = (title: string, outcome: NoticeOutcome | null, ending: string | null): SessionNotice => ({
    title, outcome, ending: ending && outcome === 'succeeded' && PLAIN_SUCCESS.test(ending) ? null : ending, fromChat: null,
    parts: textAndCode(body),
  })

  const deploy = /^The deploy of (.+?) that this session started has finished: it (succeeded|FAILED[^.\n]*)\./.exec(body)
  if (deploy) return notice(`Deploy of ${deploy[1]}`, deploy[2] === 'succeeded' ? 'succeeded' : 'failed', deploy[2]!.toLowerCase())

  const button = /^The person pressed your button session_action_\d+, ("(?:[^"\\]|\\.)*"), and it ([^.\n]+)\./.exec(body)
  if (button) {
    const outcome = button[2] === 'succeeded' ? 'succeeded' : button[2] === 'failed' ? 'failed' : null
    return notice(`Button ${button[1]!.replace(/\\"/g, '"')}`, outcome, button[2]!)
  }

  const subscription = /^Your subscription \S+ (matched|expired)\b/.exec(body)
  if (subscription) {
    const waitedFor = /^You subscribed to wait for: (.+)$/m.exec(body)?.[1] ?? 'an event'
    return subscription[1] === 'matched'
      ? notice(`Waited for: ${waitedFor}`, 'succeeded', 'it happened')
      : notice(`Waited for: ${waitedFor}`, 'stopped', 'the wait ran out')
  }

  if (/^(?:The harness process was restarted|Your previous turn did not finish: the harness process was restarted)/.test(body)) {
    return notice('The harness restarted', null, null)
  }
  if (reportKind === 'handoff') return notice('The handoff passed on what this agent had not seen', null, null)
  return notice(firstSentence(body), null, null)
}

/** A report's text with each fenced block apart, its fences dropped. The server makes a
 *  fence longer than any run of backticks inside it. */
function textAndCode(body: string): NoticePart[] {
  const parts: NoticePart[] = []
  let from = 0
  const addText = (text: string) => { if (text.trim()) parts.push({ kind: 'text', text: text.trim() }) }
  for (const block of body.matchAll(/^(`{3,})[a-z]*\n([\s\S]*?)\n?\1$/gm)) {
    addText(body.slice(from, block.index))
    parts.push({ kind: 'code', text: block[2]! })
    from = block.index + block[0].length
  }
  addText(body.slice(from))
  return parts
}

function firstSentence(text: string): string {
  const sentence = /^[^\n]+?\.(?=\s|$)/.exec(text)?.[0] ?? text.split('\n', 1)[0]!
  return sentence.length > 140 ? `${sentence.slice(0, 140)}…` : sentence
}

function withoutTags(text: string): string {
  return firstSentence(text.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim()) || 'Background task'
}

function words(tag: string): string {
  const spaced = tag.replace(/[-_]/g, ' ')
  return spaced.charAt(0).toUpperCase() + spaced.slice(1)
}
