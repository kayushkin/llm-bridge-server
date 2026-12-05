/** A model or effort the person picked on a live session, waiting on the server's answer,
 *  and the session it was picked on. */
export type PendingSettingPick = { sessionId: string; value: string }

/** What a model or effort picker shows: the pick while it waits on the server, but only
 *  on the session it was picked on; otherwise the value the session has saved.
 *
 *  The picker's state belongs to the chat page, which stays mounted when the person moves
 *  to another chat. It used to hold the pick until the saved value changed, and on
 *  2026-12-04 that showed Opus on a chat still running Fable: Opus was picked on one
 *  chat, and the next chat opened had the same saved model, so nothing reset it. Tying
 *  the pick to its session, and dropping it once the server answers, leaves the saved
 *  value as the only thing a picker shows at rest. */
export function shownSettingValue(
  pick: PendingSettingPick | null,
  activeSessionId: string | null,
  savedValue: string,
): string {
  return pick !== null && pick.sessionId === activeSessionId ? pick.value : savedValue
}
