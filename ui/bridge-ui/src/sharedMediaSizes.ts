// How large the pictures and videos of the chat are drawn, known before their bytes
// arrive, so nothing under one moves when it loads. A shared picture's record says its
// size. A video's does not, nor does a picture's the server cannot measure, so this
// browser also remembers each one it has drawn; one it has not seen gets the shape most
// of them have.
// `useDrawnMediaSize` in components/chat/SharedFiles.tsx is the hook.

export interface MediaSize {
  width: number
  height: number
}

/** The largest a picture and a video are drawn in a message (styles.css,
 *  `.bc-image-thumb img` and `.bc-shared-file-video`). */
export const SHARED_IMAGE_LIMITS: MediaSize = { width: 360, height: 240 }
export const SHARED_VIDEO_LIMITS: MediaSize = { width: 640, height: 400 }

/** The size a shared file's record says it is shown at, or undefined when it says none. */
export function statedMediaSize(file: { width_pixels?: number; height_pixels?: number }): MediaSize | undefined {
  return file.width_pixels && file.height_pixels ? { width: file.width_pixels, height: file.height_pixels } : undefined
}

/** The most sizes kept. Past it the oldest are forgotten. */
export const REMEMBERED_MEDIA_SIZES_LIMIT = 2000

const isSize = (value: unknown): value is [string, number, number] =>
  Array.isArray(value) &&
  typeof value[0] === 'string' &&
  Number.isFinite(value[1]) && value[1] > 0 &&
  Number.isFinite(value[2]) && value[2] > 0

/** The stored sizes, oldest first. Anything another version wrote reads as none. */
export function parseMediaSizes(stored: string | null): Map<string, MediaSize> {
  let parsed: unknown
  try {
    parsed = JSON.parse(stored ?? '[]')
  } catch {
    return new Map()
  }
  if (!Array.isArray(parsed)) return new Map()
  return new Map(parsed.filter(isSize).map(([key, width, height]) => [key, { width, height }]))
}

export function serializeMediaSizes(sizes: ReadonlyMap<string, MediaSize>): string {
  return JSON.stringify([...sizes].map(([key, { width, height }]) => [key, width, height]))
}

/** The sizes with one more, which goes last. */
export function withMediaSize(
  sizes: ReadonlyMap<string, MediaSize>,
  key: string,
  size: MediaSize,
  limit: number = REMEMBERED_MEDIA_SIZES_LIMIT,
): Map<string, MediaSize> {
  const others = [...sizes].filter(([candidate]) => candidate !== key)
  return new Map([...others, [key, size] as const].slice(-limit))
}

/** The size something is drawn at: its own, made smaller to fit the limits, never
 *  larger. Before its own is known, the limits themselves. */
export function drawnMediaSize(natural: MediaSize | undefined, limits: MediaSize): MediaSize {
  if (!natural) return limits
  const scale = Math.min(1, limits.width / natural.width, limits.height / natural.height)
  return { width: natural.width * scale, height: natural.height * scale }
}
