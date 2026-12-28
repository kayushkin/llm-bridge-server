// What the side-by-side view of a chat lists and how its two sides move, as pure rules
// (test/sessionComparison.test.ts). The view is components/chat/SessionComparison.tsx.

import type { SessionFile } from '@kayushkin/chat-core'
import type { GalleryImage } from './components/chat/ImageGallery'
import { textPreviewKind } from './sessionFileAttachments'
import { sessionFileKind, sessionFileViewKind } from './sessionFileReferences'

export const COMPARISON_KINDS = ['picture', 'model', 'page', 'video', 'document', 'other'] as const
export type ComparisonKind = (typeof COMPARISON_KINDS)[number]

/** What one thing of the kind is called, and several. */
export const COMPARISON_KIND_WORDS: Record<ComparisonKind, { one: string; many: string }> = {
  picture: { one: 'Picture', many: 'Pictures' },
  model: { one: '3D model', many: '3D models' },
  page: { one: 'Page', many: 'Pages' },
  video: { one: 'Video', many: 'Videos' },
  document: { one: 'Document', many: 'Documents' },
  other: { one: 'File', many: 'Other files' },
}

/** One thing posted in the chat that a side can show. */
export interface ComparisonItem {
  key: string
  name: string
  kind: ComparisonKind
  /** RFC 3339; null when the transcript does not say. */
  postedAt: string | null
  /** Null for an image a tool answered with, which is in the transcript and in no file. */
  file: SessionFile | null
  /** Set for a picture. */
  picture: GalleryImage | null
}

export function comparisonKindOf(file: SessionFile): ComparisonKind {
  const drawn = sessionFileKind(file.media_type)
  if (drawn === 'image') return 'picture'
  if (drawn === 'video') return 'video'
  switch (sessionFileViewKind(file.media_type, file.filename)) {
    case 'model': return 'model'
    case 'page':
    case 'archive': return 'page'
    case 'pdf': return 'document'
    case null: return textPreviewKind(file) ? 'document' : 'other'
  }
}

/**
 * Everything posted in the chat, the most recent first: every file shared into the
 * session, by the server's list (oldest first), and the images tools answered with that
 * the transcript on screen holds. Two things posted at one moment keep the order they were
 * posted in.
 */
export function comparisonItems(
  files: readonly SessionFile[],
  transcriptImages: readonly GalleryImage[],
  pictureOfFile: (file: SessionFile) => GalleryImage,
): ComparisonItem[] {
  const oldestFirst: ComparisonItem[] = files.map((file) => {
    const kind = comparisonKindOf(file)
    const picture = kind === 'picture' ? pictureOfFile(file) : null
    return { key: picture?.key ?? file.file_id, name: file.filename, kind, postedAt: file.created_at, file, picture }
  })
  const listed = new Set(oldestFirst.map((item) => item.key))
  for (const picture of transcriptImages) {
    if (listed.has(picture.key)) continue
    listed.add(picture.key)
    oldestFirst.push({
      key: picture.key, name: picture.name, kind: 'picture',
      postedAt: picture.sharedAt ?? picture.toolResultAt ?? null, file: picture.sharedFile ?? null, picture,
    })
  }
  return oldestFirst
    .map((item, position) => ({ item, position, moment: item.postedAt === null ? 0 : Date.parse(item.postedAt) }))
    .sort((a, b) => b.moment - a.moment || b.position - a.position)
    .map(({ item }) => item)
}

export type ComparisonSide = 'left' | 'right'

/**
 * What the two sides open on: the thing the person came from, or else the newest, and
 * beside it the version before it — the next older thing of the same kind, else the next
 * newer one, else whatever is nearest. The older of the two stands on the left, so left to
 * right reads before to after.
 */
export function openingSides(items: readonly ComparisonItem[], startKey: string | null): Record<ComparisonSide, string | null> {
  const found = items.findIndex((item) => item.key === startKey)
  const start = found < 0 ? 0 : found
  if (!items[start]) return { left: null, right: null }
  const { kind } = items[start]
  const older = items.slice(start + 1)
  const newer = items.slice(0, start).reverse()
  const sameKind = (item: ComparisonItem) => item.kind === kind
  const beside = older.find(sameKind) ?? newer.find(sameKind) ?? older[0] ?? newer[0]
  if (!beside) return { left: null, right: items[start].key }
  return newer.includes(beside)
    ? { left: items[start].key, right: beside.key }
    : { left: beside.key, right: items[start].key }
}

/** The next thing posted before or after the one a side shows, passing over what the other
 *  side shows. Null at the end of the list: time has a first and a last, so it does not wrap. */
export function steppedKey(
  items: readonly ComparisonItem[], key: string | null, otherKey: string | null, direction: 'older' | 'newer',
): string | null {
  const from = items.findIndex((item) => item.key === key)
  if (from < 0) return null
  const delta = direction === 'older' ? 1 : -1
  let to = from + delta
  if (items[to]?.key === otherKey) to += delta
  return items[to]?.key ?? null
}

/** The kinds the list holds, in the order the filter shows them. */
export function kindsIn(items: readonly ComparisonItem[]): ComparisonKind[] {
  const held = new Set(items.map((item) => item.kind))
  return COMPARISON_KINDS.filter((kind) => held.has(kind))
}

/** The items whose name or file id holds every word typed. */
export function matchingItems(items: readonly ComparisonItem[], query: string, kind: ComparisonKind | null): ComparisonItem[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  return items.filter((item) => {
    if (kind !== null && item.kind !== kind) return false
    const text = `${item.name} ${item.file?.file_id ?? ''}`.toLowerCase()
    return words.every((word) => text.includes(word))
  })
}

/** What a message calls a thing: the file's id, which the chat draws as its chip and an
 *  agent can look up, or the name of an image that has none. */
export function referenceTo(item: ComparisonItem): string {
  return item.file?.file_id ?? item.name
}

/** The words that open a message about the two things on screen. */
export function comparisonMention(left: ComparisonItem, right: ComparisonItem): string {
  return `Comparing ${referenceTo(left)} (left) with ${referenceTo(right)} (right): `
}
