// The room the answer tray (`components/chat/QuestionTray.tsx`) will take above the
// message box, known before its own reads have answered.
//
// The tray waits on three reads, and the chat is on screen before them. Drawn when they
// answered, it pushed the whole transcript up by its height: 36px on nearly every chat
// opened, and the height of an open tray on one left open. A layout-shift score does not
// count this, because the text moves by scrolling.
//
// Two things say what is coming. This browser remembers how tall each chat's tray last
// was. And the sidebar holds every chat's open items, kept up to date, so they outrank
// the memory: a chat that got a question since has a tray, and one that was answered
// elsewhere has none.

/** The most chats whose tray's height is kept. Past it the chats opened longest ago go. */
export const TRAY_ROOMS_REMEMBERED_LIMIT = 500

/** One chat's tray as it last was. */
export interface RememberedTrayRoom {
  sessionId: string
  /** Its height, 0 when nothing waited and no tray was drawn. */
  heightPixels: number
}

/** The stored list, the chat opened longest ago first. What is not a row of it is dropped. */
export function parseTrayRooms(stored: string | null): RememberedTrayRoom[] {
  if (!stored) return []
  let parsed: unknown
  try {
    parsed = JSON.parse(stored)
  } catch {
    return []
  }
  if (!Array.isArray(parsed)) return []
  const rooms: RememberedTrayRoom[] = []
  for (const row of parsed) {
    if (typeof row !== 'object' || row === null) continue
    const { sessionId, heightPixels } = row as Readonly<Record<string, unknown>>
    if (typeof sessionId !== 'string' || sessionId === '') continue
    if (typeof heightPixels !== 'number' || !Number.isFinite(heightPixels) || heightPixels < 0) continue
    rooms.push({ sessionId, heightPixels })
  }
  return rooms
}

/** The list with one chat's tray as it is now, placed last as the one opened most recently. */
export function withTrayRoom(
  rooms: readonly RememberedTrayRoom[],
  room: RememberedTrayRoom,
  limit: number = TRAY_ROOMS_REMEMBERED_LIMIT,
): RememberedTrayRoom[] {
  return [...rooms.filter(({ sessionId }) => sessionId !== room.sessionId), room].slice(-limit)
}

/** The room to hold for a tray whose reads have not answered: none, one line, or so many
 *  pixels. A hidden tray is one line at any width and in any theme, so it is held as a
 *  line and never by a remembered height. */
export type ExpectedTrayRoom = 'none' | 'line' | number

export function expectedTrayRoom(known: {
  /** Whether the sidebar's reads hold something open for this chat, null before they
   *  have answered. */
  hasOpenItems: boolean | null
  /** How tall this chat's tray last was in this browser, null for a chat not opened. */
  rememberedHeightPixels: number | null
  /** The tray is folded to its one line. */
  hidden: boolean
}): ExpectedTrayRoom {
  const remembered = known.rememberedHeightPixels ?? 0
  if (!(known.hasOpenItems ?? remembered > 0)) return 'none'
  return known.hidden || remembered === 0 ? 'line' : remembered
}

/** The chats with something open, by the client that read them: each connected server has
 *  a client of its own, and its chats are not in this server's list. */
const chatsWithOpenItemsByClient = new WeakMap<object, ReadonlySet<string>>()

/** Called with every chat that has something open, each time all of the reads behind that
 *  list have answered. */
export function noteChatsWithOpenItems(client: object, sessionIds: ReadonlySet<string>): void {
  chatsWithOpenItemsByClient.set(client, sessionIds)
}

/** Whether the chat has something open, or null when no list says. */
export function chatHasOpenItems(client: object, sessionId: string): boolean | null {
  return chatsWithOpenItemsByClient.get(client)?.has(sessionId) ?? null
}
