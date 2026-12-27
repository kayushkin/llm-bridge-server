// What the chat says about a file shared into a session, as pure rules so they are
// tested (test/sessionFileReferences.test.ts). The chip and its panel are
// components/chat/SessionFileChip.tsx; the cards that carry the chip are
// components/chat/SharedFiles.tsx.

import type { SessionFile } from '@kayushkin/chat-core'
import { newestSharedNoLaterThan } from './sessionImageMentions'
import { readConnectedServerSessionRef, writeConnectedServerSessionRef } from './serverListings'

/** Build a bookmark from the owning session only. The current tab can have
 *  unrelated filters or a local session behind a connected server's thread. */
export function sessionFileRoute(chat: string, file: SessionFile, connectionId: string | null): string {
  const params = new URLSearchParams()
  if (connectionId === null) {
    params.set('session', file.session_id)
  } else {
    params.set('view', 'connected-server')
    writeConnectedServerSessionRef(params, { connectionId, sessionId: file.session_id })
  }
  params.set('file', file.file_id)
  return `${chat}?${params}`
}

/** Wait for the thread named in the URL. Another server can have the same ids. */
export function linkedFileId(params: URLSearchParams, sessionId: string, connectionId: string | null): string | null {
  const peer = readConnectedServerSessionRef(params)
  if (peer || params.get('view') === 'connected-server') {
    if (!peer || peer.connectionId !== connectionId || peer.sessionId !== sessionId) return null
  } else if (connectionId !== null || params.get('session') !== sessionId) {
    return null
  }
  return params.get('file')
}

/** The session and file a content address names. */
export interface SessionFileAddress {
  sessionId: string
  fileId: string
}

/**
 * The session file a link or image address points at, or null for any other address.
 *
 * An agent that wants a picture in its reply often pastes the address the chat reads
 * the bytes from — `…/sessions/<session id>/files/<file id>/content`, with or without
 * `?inline=true` — as a markdown image or link. That address names a record the chat
 * already holds, so the chat draws the record's chip there instead of a bare picture.
 * Only the path decides: whatever host and prefix the address carries, the two ids are
 * the last thing before `/content`.
 */
export function sessionFileAddressOf(address: string): SessionFileAddress | null {
  const path = address.split(/[?#]/, 1)[0] ?? ''
  const match = /(?:^|\/)sessions\/([^/]+)\/files\/([^/]+)\/content$/.exec(path)
  if (!match) return null
  try {
    return { sessionId: decodeURIComponent(match[1]!), fileId: decodeURIComponent(match[2]!) }
  } catch {
    // A malformed escape names nothing.
    return null
  }
}

/**
 * The path on the agent's machine that a markdown link points at, or null when the
 * link is not one to such a path.
 *
 * An agent that wants to hand over a file often links the path it sees the file at —
 * `[Download the fitting](</home/agent/files/fitting.zip>)` — which a browser can open
 * nowhere. The markdown reader hands the link over percent-encoded, so the path is
 * decoded here, and a line an agent points at (`:42`, `#L42`) is split off. Only an
 * absolute path counts. Whether it names a file is for the caller to find out from the
 * records it holds: a link to one of the site's own pages is an absolute path too.
 */
export function localPathOfLink(address: string): { path: string; line: number | null } | null {
  if (!address.startsWith('/') || address.startsWith('//')) return null
  let decoded: string
  try {
    decoded = decodeURIComponent(address)
  } catch {
    // A malformed escape names nothing.
    return null
  }
  const lineInFragment = /#L(\d+)(?:-L?\d+)?$/.exec(decoded)
  if (lineInFragment) return { path: decoded.slice(0, lineInFragment.index), line: Number(lineInFragment[1]) }
  const lineInSuffix = /:(\d+)(?:[-:]\d+)?$/.exec(decoded)
  if (lineInSuffix) return { path: decoded.slice(0, lineInSuffix.index), line: Number(lineInSuffix[1]) }
  return { path: decoded, line: null }
}

/**
 * The shared file a path on the agent's machine names, or null.
 *
 * Two paths name a shared file: the copy the server made for the agent (`path`, which
 * holds the file's id and so names one record), and the place the agent shared it from
 * (`source_path`). An agent can share from one place several times — the same render
 * made again — so a source path means the newest file shared from it no later than the
 * message. Only the whole path matches, never the file name alone.
 */
export function sessionFileAtLocalPath<T extends { file: SessionFile }>(
  shared: Iterable<T>,
  path: string,
  writtenAt: string | null,
): T | null {
  const fromHere: { shown: T; sharedAt: string }[] = []
  for (const shown of shared) {
    if (shown.file.path === path) return shown
    if (shown.file.source_path === path) fromHere.push({ shown, sharedAt: shown.file.created_at })
  }
  return newestSharedNoLaterThan(fromHere, writtenAt)?.shown ?? null
}

/** How the chat shows a shared file: drawn, played, or only named. */
export type SessionFileKind = 'image' | 'video' | 'file'

export function sessionFileKind(mediaType: string): SessionFileKind {
  if (mediaType.startsWith('image/')) return 'image'
  if (mediaType.startsWith('video/')) return 'video'
  return 'file'
}

/** How the chat can open a shared file that is neither drawn nor played, or null when
 *  it can only be downloaded: a web page runs in a sandboxed frame, a PDF opens in the
 *  browser's own reader, and a .glb opens in the 3D viewer. The viewer is components/chat/SessionFileViewer.tsx. */
export type SessionFileViewKind = 'page' | 'archive' | 'pdf' | 'model'

export function sessionFileViewKind(mediaType: string, filename: string): SessionFileViewKind | null {
  const bare = mediaType.split(';')[0]!.trim().toLowerCase()
  if (bare === 'text/html') return 'page'
  // A deliberate naming convention keeps ordinary ZIP downloads unchanged.
  if (bare === 'application/zip' && /(?:^|[ ._-])viewer\.zip$/i.test(filename)) return 'archive'
  if (bare === 'application/pdf') return 'pdf'
  // Most machines have no type on file for a .glb and call it plain bytes.
  if (bare === 'model/gltf-binary' || /\.glb$/i.test(filename)) return 'model'
  return null
}

const GLYPH_BY_KIND: Record<SessionFileKind, string> = { image: '🖼', video: '🎬', file: '📄' }

export function sessionFileGlyph(kind: SessionFileKind): string {
  return GLYPH_BY_KIND[kind]
}

/** Who a file's card names as its sharer: the agent, or the person's name the
 *  transcript recorded for the share. */
export function sessionFileSharerText(file: Pick<SessionFile, 'shared_by'>, personName: string | null): string {
  if (file.shared_by === 'agent') return 'the agent'
  return personName || 'a person'
}

/** One line of a file's panel. `format` says how the value is drawn: as text, as a
 *  path in code, as a time, or as a session's own chip. */
export interface SessionFileFact {
  label: string
  value: string
  format: 'text' | 'path' | 'time' | 'session' | 'id'
}

/**
 * Everything the chat knows about a shared file, in the order the panel lists it:
 * what it is, who put it in which chat and when, then where it came from. A fact the
 * server did not record is left out, never guessed: a file shared before origins were
 * recorded has no "Shared from" line.
 */
export function sessionFileFacts(
  file: SessionFile,
  context: { personName: string | null; formatBytes: (bytes: number) => string },
): SessionFileFact[] {
  const facts: SessionFileFact[] = [
    { label: 'File id', value: file.file_id, format: 'id' },
    { label: 'Kind', value: `${file.media_type} · ${context.formatBytes(file.size_bytes)}`, format: 'text' },
    { label: 'Shared by', value: sessionFileSharerText(file, context.personName), format: 'text' },
    { label: 'Shared', value: file.created_at, format: 'time' },
    { label: 'In chat', value: file.session_id, format: 'session' },
  ]
  if (file.generation) {
    facts.push({ label: 'Made from the prompt', value: file.generation.prompt, format: 'text' })
    for (const reference of file.generation.reference_image_paths ?? []) {
      facts.push({ label: 'Reference image', value: reference, format: 'path' })
    }
    facts.push({ label: 'Made by', value: file.generation.instance_id, format: 'text' })
  }
  if (file.source_path) facts.push({ label: 'Shared from', value: file.source_path, format: 'path' })
  if (file.path) facts.push({ label: "Agent's copy", value: file.path, format: 'path' })
  return facts
}

/** What a folded group of pictures is called. */
export function imageGroupLabel(count: number): string {
  return `${count} images`
}
