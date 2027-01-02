// The addresses of what the chat page shows.
//
// A row that opens a session, a project or a conversation in place also has an
// address, so that a middle click opens it in a new tab. Each address is written
// here once, in the parameters `BridgeChat` reads when it loads. A null address
// means the host routes no such page, and the row is then a plain button.

import { writeConnectedServerSessionRef, type ConnectedServerSessionRef } from './serverListings'

/** One of this server's sessions, open in the chat. */
export function chatSessionAddress(chatRoute: string, sessionId: string): string | null {
  return chatRoute ? `${chatRoute}?session=${encodeURIComponent(sessionId)}` : null
}

/** A connected server's session, open in the chat. The chat reads `?server=` only
 *  in its connected-server view, and drops it from the address without one. */
export function chatConnectedServerSessionAddress(chatRoute: string, ref: ConnectedServerSessionRef): string | null {
  if (!chatRoute) return null
  const params = new URLSearchParams({ view: 'connected-server' })
  writeConnectedServerSessionRef(params, ref)
  return `${chatRoute}?${params}`
}

/** One project's page in the chat's projects view, or the list of projects for null. */
export function chatProjectAddress(chatRoute: string, projectId: string | null): string | null {
  if (!chatRoute) return null
  const params = new URLSearchParams({ view: 'projects' })
  if (projectId) params.set('project', projectId)
  return `${chatRoute}?${params}`
}

/** The page of the team a chat leads. */
export function chatTeamAddress(chatRoute: string, leadSessionId: string): string | null {
  return chatRoute ? `${chatRoute}?${new URLSearchParams({ view: 'team', lead: leadSessionId })}` : null
}

/** The chat's work graph. */
export function chatWorkGraphAddress(chatRoute: string): string | null {
  return chatRoute ? `${chatRoute}?view=work-graph` : null
}

/** A multichat conversation where the chat's thread is. */
export function chatConversationAddress(chatRoute: string, roomId: string): string | null {
  return chatRoute ? `${chatRoute}?${new URLSearchParams({ view: 'conversation', room: roomId })}` : null
}
