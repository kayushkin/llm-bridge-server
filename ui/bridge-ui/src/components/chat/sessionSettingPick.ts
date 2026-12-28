/** A model, an effort or a switch the person picked on a live session, waiting on the
 *  server's answer, and the session it was picked on. */
export type PendingSettingPick<Value> = { sessionId: string; value: Value }

/** What a model or effort picker shows: the pick while it waits on the server, but only
 *  on the session it was picked on; otherwise the value the session has saved.
 *
 *  The picker's state belongs to the chat page, which stays mounted when the person moves
 *  to another chat. It used to hold the pick until the saved value changed, and on
 *  2026-12-04 that showed Opus on a chat still running Fable: Opus was picked on one
 *  chat, and the next chat opened had the same saved model, so nothing reset it. Tying
 *  the pick to its session, and dropping it once the server answers, leaves the saved
 *  value as the only thing a picker shows at rest. */
export function shownSettingValue<Value>(
  pick: PendingSettingPick<Value> | null,
  activeSessionId: string | null,
  savedValue: Value,
): Value {
  return pick !== null && pick.sessionId === activeSessionId ? pick.value : savedValue
}
