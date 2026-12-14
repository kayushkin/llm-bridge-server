// Which sessions are heralds, and the mark that says so.
//
// A herald is a session an agent or a scheduled job opened to tell the reader
// something or ask them something: a reminder, an alert, a request to approve.
// The reader did not start it, so wherever a session is listed by name it carries
// this mark, and a row of heralds does not read as a row of the reader's own chats.
// The sidebar row, the session header and the session chip all draw the same one.

/** What a session list row, a session summary and a session chip all hold. */
export interface SessionKindFacts {
  sessionId: string
  type: string
  purpose: string
}

/**
 * Whether the session is a herald. The server stores `type: herald` and
 * `purpose: herald` on the sessions the `ask` worker opens, and gives them an id
 * that starts `herald-`. Any one of the three is enough: a session summary read
 * from an older server, or from a connected server, may carry only some of them.
 */
export function isHeraldSession(session: SessionKindFacts): boolean {
  return (
    session.type === 'herald' ||
    session.purpose === 'herald' ||
    session.sessionId.startsWith('herald-')
  )
}

/** The mark drawn beside a herald's name. */
export const HERALD_MARK = '📣'

/** What the mark means, for its hover label and for a screen reader. */
export const HERALD_MARK_LABEL = 'Herald: an agent or a scheduled job sent you this'

/**
 * A session's name as one line of text, with the mark first when it is a herald:
 * for a place that takes only a string, such as the phone's top bar. A session
 * with no name yet is called by its id, as every list calls it.
 */
export function sessionNameWithHeraldMark(session: SessionKindFacts & { displayName: string }): string {
  const name = session.displayName || session.sessionId
  return isHeraldSession(session) ? `${HERALD_MARK} ${name}` : name
}
