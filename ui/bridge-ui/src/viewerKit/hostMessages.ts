// What an interactive page and the chat that shows it say to each other.
//
// The page runs in a frame with an origin of its own, so posting a message is the only
// way out of it. It can ask the chat to do two things: open the picture editor on a
// snapshot, and close the viewer. Neither sends anything: the person still has to press
// Attach and then Send. Everything from the page is untrusted, so the chat reads a message
// through `readPageMessage`, which refuses anything but these.

export const VIEWER_PROTOCOL = 'bridge-viewer/1'

/** A snapshot past this is not one the kit made. */
export const MAXIMUM_SNAPSHOT_BYTES = 50 * 1024 * 1024
const MAXIMUM_TEXT = 8000

/** Raster types only: an SVG is a document that can carry scripts. */
const SNAPSHOT_TYPES = new Set(['image/png', 'image/jpeg', 'image/webp'])

export type PageMessage =
  | { type: 'ready' }
  | { type: 'close' }
  | { type: 'mark-up'; picture: Blob; name: string; showing: string }

export type HostMessage = { protocol: typeof VIEWER_PROTOCOL; type: 'host'; canMarkUp: true }

export function pageMessage(message: PageMessage): PageMessage & { protocol: string } {
  return { protocol: VIEWER_PROTOCOL, ...message }
}

export function hostMessage(): HostMessage {
  return { protocol: VIEWER_PROTOCOL, type: 'host', canMarkUp: true }
}

export function isHostMessage(data: unknown): data is HostMessage {
  const message = data as Partial<HostMessage> | null
  return typeof message === 'object' && message !== null
    && message.protocol === VIEWER_PROTOCOL && message.type === 'host'
}

/** The message a page posted, or null when it is not one the chat acts on. */
export function readPageMessage(data: unknown): PageMessage | null {
  if (typeof data !== 'object' || data === null) return null
  const message = data as Record<string, unknown>
  if (message.protocol !== VIEWER_PROTOCOL) return null
  if (message.type === 'ready' || message.type === 'close') return { type: message.type }
  if (message.type !== 'mark-up') return null
  const { picture, name, showing } = message
  if (!(picture instanceof Blob) || !SNAPSHOT_TYPES.has(picture.type) || picture.size > MAXIMUM_SNAPSHOT_BYTES) return null
  if (typeof name !== 'string' || typeof showing !== 'string') return null
  return { type: 'mark-up', picture, name: name.slice(0, 200), showing: showing.slice(0, MAXIMUM_TEXT) }
}
