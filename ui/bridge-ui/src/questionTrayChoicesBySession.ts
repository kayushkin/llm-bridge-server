// What a person did with the answer tray of each chat, kept in this browser so
// the tray is as they left it when they come back to that chat: shown or hidden,
// and each of its sections folded or open. The tray is mounted anew for every
// chat, so without this each switch between chats put it back to how it starts.
//
// Kept per chat and not once for every chat, because opening one chat's tray to
// answer it says nothing about the next chat's. A chat with no row here has had
// no click, and its tray starts hidden (`trayIsHidden` in `questionTray.ts`).
//
// The pure rules are tested in test/questionTrayChoicesBySession.test.ts; the
// reads and writes of the browser's storage are in
// components/chat/questionTrayPreferences.ts.

/** The most chats whose choices are kept. Past it the chats whose trays were
 *  touched longest ago are forgotten, and their trays start hidden again; a
 *  list that only grew would fill the browser's storage over the years. */
export const QUESTION_TRAY_CHATS_REMEMBERED_LIMIT = 500

/** What a person chose on one chat's tray. A field is absent until they click
 *  the control it records, and a control nobody clicked follows the tray's own
 *  rules. */
export interface QuestionTrayChoices {
  /** True after Show, false after Hide. */
  trayShown?: boolean
  noticesFolded?: boolean
  looseEndsFolded?: boolean
  remarksFolded?: boolean
}

/** One chat's choices as stored, under the chat's session id. */
export interface QuestionTrayChoicesOfSession extends QuestionTrayChoices {
  sessionId: string
}

const CHOICE_FIELDS = ['trayShown', 'noticesFolded', 'looseEndsFolded', 'remarksFolded'] as const

/** Only the fields of `candidate` that hold a choice: a boolean under a known
 *  name. Anything else another version wrote is left out. */
function choicesIn(candidate: Readonly<Record<string, unknown>>): QuestionTrayChoices {
  const choices: QuestionTrayChoices = {}
  for (const field of CHOICE_FIELDS) {
    const value = candidate[field]
    if (typeof value === 'boolean') choices[field] = value
  }
  return choices
}

/** The stored list, the chat whose tray was touched longest ago first. Anything
 *  that is not a list reads as no choices, a row with no session id is dropped,
 *  and of two rows for one chat the later one is kept. */
export function parseQuestionTrayChoicesBySession(stored: string | null): QuestionTrayChoicesOfSession[] {
  if (!stored) return []
  let parsed: unknown
  try {
    parsed = JSON.parse(stored)
  } catch {
    return []
  }
  if (!Array.isArray(parsed)) return []
  const newestRowBySessionId = new Map<string, QuestionTrayChoicesOfSession>()
  for (const row of parsed) {
    if (typeof row !== 'object' || row === null) continue
    const candidate = row as Readonly<Record<string, unknown>>
    const sessionId = candidate.sessionId
    if (typeof sessionId !== 'string' || sessionId === '') continue
    // Deleted first, so a chat written twice takes the place of its later row.
    newestRowBySessionId.delete(sessionId)
    newestRowBySessionId.set(sessionId, { sessionId, ...choicesIn(candidate) })
  }
  return [...newestRowBySessionId.values()]
}

/** What the person chose on one chat's tray: nothing, for a chat with no row. */
export function questionTrayChoicesOfSession(
  choicesBySession: readonly QuestionTrayChoicesOfSession[],
  sessionId: string,
): QuestionTrayChoices {
  const row = choicesBySession.find((candidate) => candidate.sessionId === sessionId)
  return row ? choicesIn(row as unknown as Readonly<Record<string, unknown>>) : {}
}

/** The list after one click on a chat's tray. `change` is laid over what the
 *  chat already had, so a fold of the notices keeps whether the tray is shown.
 *  The chat goes last, as the one touched most recently; when the list is then
 *  over the limit, the chats touched longest ago are dropped. */
export function withQuestionTrayChoice(
  choicesBySession: readonly QuestionTrayChoicesOfSession[],
  sessionId: string,
  change: QuestionTrayChoices,
  limit: number = QUESTION_TRAY_CHATS_REMEMBERED_LIMIT,
): QuestionTrayChoicesOfSession[] {
  const others = choicesBySession.filter((candidate) => candidate.sessionId !== sessionId)
  const next = [
    ...others,
    { sessionId, ...questionTrayChoicesOfSession(choicesBySession, sessionId), ...choicesIn({ ...change }) },
  ]
  return next.length > limit ? next.slice(next.length - limit) : next
}
