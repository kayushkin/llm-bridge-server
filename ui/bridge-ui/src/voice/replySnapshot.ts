import type { Entry, TurnModel } from '@kayushkin/chat-core'
import type { ReplyMessage } from './replyReader'

/** Only the newest turns can hold anything not yet read. */
const TURNS_LOOKED_AT = 3

interface MessageParts {
  turnId: string
  texts: Entry[]
  results: Entry[]
  hasToolCall: boolean
  phase: string | undefined
  /** Where its last entry stands among all that were looked at. */
  lastPosition: number
}

/** The assistant's messages of a chat's newest turns, as the Turns view shows
 *  them: what it hides (a second copy, a subagent's work) is left out, and so
 *  are thinking, tool calls and errors, which are never read aloud.
 *
 *  A message keeps one id from its first streamed word to the stored copy that
 *  replaces it when the turn ends, so nothing is read twice. */
export function replyMessagesOf(model: TurnModel | undefined): ReplyMessage[] {
  if (!model) return []
  const messages = new Map<string, MessageParts>()
  let position = 0
  for (const turn of model.turns.slice(-TURNS_LOOKED_AT)) {
    for (const entryId of turn.entryIds) {
      const entry = model.entries[entryId]
      if (!entry || entry.duplicate || entry.harnessParentId || entry.role === 'user') continue
      // Records of the session's state come in the middle of a message and say
      // nothing about whether it has ended.
      if (!['text', 'thinking', 'tool_call', 'result', 'error'].includes(entry.kind)) continue
      position++
      if (entry.kind === 'thinking' || entry.kind === 'error') continue
      const id = entry.messageId ?? entry.id
      let parts = messages.get(id)
      if (!parts) {
        parts = { turnId: turn.id, texts: [], results: [], hasToolCall: false, phase: undefined, lastPosition: 0 }
        messages.set(id, parts)
      }
      parts.lastPosition = position
      if (entry.kind === 'tool_call') parts.hasToolCall = true
      else if (entry.kind === 'result') parts.results.push(entry)
      else {
        parts.texts.push(entry)
        parts.phase = entry.messagePhase ?? parts.phase
      }
    }
  }
  const spoken: ReplyMessage[] = []
  for (const [id, parts] of messages) {
    const entries = parts.texts.some((entry) => entry.text) ? parts.texts : parts.results
    const text = entries.map((entry) => entry.text ?? '').join('')
    if (text === '') continue
    // Some harnesses end a turn by giving the whole answer once more.
    if (entries === parts.results && spoken.some((other) => other.turnId === parts.turnId && other.text.trim() === text.trim())) continue
    spoken.push({
      id,
      turnId: parts.turnId,
      text,
      complete: parts.lastPosition < position || entries.every(isWhole),
      // The Turns view's own rule for a remark made on the way to the answer.
      commentary: parts.phase === 'commentary' || (parts.phase !== 'final_answer' && parts.hasToolCall),
    })
  }
  return spoken
}

function isWhole(entry: Entry): boolean {
  return entry.origin !== 'live' || entry.kind === 'result' || entry.wholeBlocksText === entry.text
}
