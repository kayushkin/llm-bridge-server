import { describe, expect, it } from 'vitest'
import type { SessionFile } from '@kayushkin/chat-core'
import {
  imageGroupLabel,
  linkedFileId,
  localPathOfLink,
  sessionFileAddressOf,
  sessionFileAtLocalPath,
  sessionFileFacts,
  sessionFileGlyph,
  sessionFileKind,
  sessionFileRoute,
  sessionFileSharerText,
  sessionFileViewKind,
} from '../src/sessionFileReferences'

const formatBytes = (bytes: number) => `${bytes} B`

function sharedFile(overrides: Partial<SessionFile> = {}): SessionFile {
  return {
    file_id: 'file_000042',
    session_id: 'br_1700000000000000001',
    filename: 'hood.png',
    media_type: 'image/png',
    size_bytes: 2048,
    shared_by: 'agent',
    path: '/srv/session-files/br_1700000000000000001/file_000042/hood.png',
    created_at: '2026-11-17T23:12:28Z',
    ...overrides,
  }
}

describe('links to a shared file', () => {
  const file = sharedFile({ session_id: 'chat/1+a&b', file_id: 'file_000042' })

  it('opens only in the owning chat and keeps the host route', () => {
    const route = sessionFileRoute('/chat', file, null)
    expect(route).toBe('/chat?session=chat%2F1%2Ba%26b&file=file_000042')
    const params = new URL(route, 'https://example.org').searchParams
    expect(linkedFileId(params, file.session_id, null)).toBe(file.file_id)
    expect(linkedFileId(params, 'other', null)).toBeNull()
    expect(linkedFileId(params, file.session_id, 'peer')).toBeNull()
    params.delete('file')
    expect(linkedFileId(params, file.session_id, null)).toBeNull()
  })

  it('keeps a connected server’s file separate from identical ids here or elsewhere', () => {
    const params = new URL(sessionFileRoute('/', file, 'remote'), 'https://example.org').searchParams
    expect(params.get('view')).toBe('connected-server')
    expect(params.has('session')).toBe(false)
    expect(linkedFileId(params, file.session_id, 'remote')).toBe(file.file_id)
    params.set('session', file.session_id)
    expect(linkedFileId(params, file.session_id, null)).toBeNull()
    expect(linkedFileId(params, file.session_id, 'other')).toBeNull()
    expect(linkedFileId(params, 'other', 'remote')).toBeNull()
  })
})

describe('sessionFileAddressOf', () => {
  it('reads the session and file out of the address the chat draws a picture from', () => {
    expect(sessionFileAddressOf('/api/bridge/sessions/br_1700000000000000001/files/file_000042/content?inline=true')).toEqual({
      sessionId: 'br_1700000000000000001',
      fileId: 'file_000042',
    })
  })

  it('reads the download address, with no query', () => {
    expect(sessionFileAddressOf('/api/bridge/sessions/br_1/files/file_000007/content')).toEqual({ sessionId: 'br_1', fileId: 'file_000007' })
  })

  it('reads it whatever host and prefix come before', () => {
    expect(sessionFileAddressOf('https://chat.example/bridge/sessions/br_1/files/file_000007/content#top')).toEqual({
      sessionId: 'br_1',
      fileId: 'file_000007',
    })
    expect(sessionFileAddressOf('sessions/br_1/files/file_000007/content')).toEqual({ sessionId: 'br_1', fileId: 'file_000007' })
  })

  it('decodes an escaped id', () => {
    expect(sessionFileAddressOf('/sessions/herald%2Dx/files/file_000007/content')?.sessionId).toBe('herald-x')
  })

  it('answers null for any other address', () => {
    for (const address of [
      '',
      'https://example.com/picture.png',
      '/api/bridge/sessions/br_1/files',
      '/api/bridge/sessions/br_1/files/file_000007',
      '/api/bridge/sessions/br_1/files/file_000007/content/extra',
      '/api/bridge/sessions/br_1/entries/12/images/0',
      '/subsessions/br_1/files/file_000007/content',
      '/sessions/%E0%A4%A/files/file_000007/content',
    ]) {
      expect(sessionFileAddressOf(address), address).toBeNull()
    }
  })
})

describe('sessionFileKind', () => {
  it('tells a picture, a video and any other file apart by media type', () => {
    expect(sessionFileKind('image/jpeg')).toBe('image')
    expect(sessionFileKind('video/mp4')).toBe('video')
    expect(sessionFileKind('application/zip')).toBe('file')
    expect(sessionFileKind('text/markdown')).toBe('file')
  })

  it('gives each kind its own glyph', () => {
    const glyphs = (['image', 'video', 'file'] as const).map(sessionFileGlyph)
    expect(new Set(glyphs).size).toBe(3)
  })
})

describe('sessionFileSharerText', () => {
  it('names the agent for a file the agent shared, whatever person label came along', () => {
    expect(sessionFileSharerText({ shared_by: 'agent' }, 'Dana')).toBe('the agent')
  })

  it("names the person by the transcript's label, and says so when there is none", () => {
    expect(sessionFileSharerText({ shared_by: 'user' }, 'Dana')).toBe('Dana')
    expect(sessionFileSharerText({ shared_by: 'user' }, null)).toBe('a person')
  })
})

describe('sessionFileFacts', () => {
  it('lists the id first, then what it is, who shared it into which chat and when', () => {
    const facts = sessionFileFacts(sharedFile(), { personName: null, formatBytes })
    expect(facts.map((fact) => fact.label)).toEqual(['File id', 'Kind', 'Shared by', 'Shared', 'In chat', "Agent's copy"])
    expect(facts[0]).toEqual({ label: 'File id', value: 'file_000042', format: 'id' })
    expect(facts[1]!.value).toBe('image/png · 2048 B')
    expect(facts[2]!.value).toBe('the agent')
    expect(facts[3]).toEqual({ label: 'Shared', value: '2026-11-17T23:12:28Z', format: 'time' })
    expect(facts[4]).toEqual({ label: 'In chat', value: 'br_1700000000000000001', format: 'session' })
  })

  it('says where an agent took the file from when the server recorded it', () => {
    const facts = sessionFileFacts(sharedFile({ source_path: '/work/renders/hood.png' }), { personName: null, formatBytes })
    expect(facts).toContainEqual({ label: 'Shared from', value: '/work/renders/hood.png', format: 'path' })
  })

  it('leaves the origin out when none was recorded, rather than guessing one', () => {
    const labels = sessionFileFacts(sharedFile(), { personName: null, formatBytes }).map((fact) => fact.label)
    expect(labels).not.toContain('Shared from')
    expect(labels).not.toContain('Made from the prompt')
  })

  it('gives the prompt, each reference image and the instance of a generated image', () => {
    const facts = sessionFileFacts(
      sharedFile({
        source_path: '/work/images/crab.png',
        generation: { prompt: 'a red crab in a navy beret', reference_image_paths: ['/work/a.png', '/work/b.png'], instance_id: 'inst-image' },
      }),
      { personName: null, formatBytes },
    )
    expect(facts.filter((fact) => fact.label === 'Reference image').map((fact) => fact.value)).toEqual(['/work/a.png', '/work/b.png'])
    expect(facts).toContainEqual({ label: 'Made from the prompt', value: 'a red crab in a navy beret', format: 'text' })
    expect(facts).toContainEqual({ label: 'Made by', value: 'inst-image', format: 'text' })
  })

  it('names the person who uploaded a file', () => {
    const facts = sessionFileFacts(sharedFile({ shared_by: 'user' }), { personName: 'Dana', formatBytes })
    expect(facts.find((fact) => fact.label === 'Shared by')!.value).toBe('Dana')
  })
})

describe('imageGroupLabel', () => {
  it('counts the pictures', () => {
    expect(imageGroupLabel(6)).toBe('6 images')
  })
})

describe('localPathOfLink', () => {
  it('reads the path an agent linked, decoding what the markdown reader encoded', () => {
    expect(localPathOfLink('/srv/session-files/br_1/file_000042/Lineup%20-%20three%20fittings.zip')).toEqual({
      path: '/srv/session-files/br_1/file_000042/Lineup - three fittings.zip',
      line: null,
    })
  })

  it('splits off the line an agent pointed at, written either way', () => {
    expect(localPathOfLink('/work/app/server.go:42')).toEqual({ path: '/work/app/server.go', line: 42 })
    expect(localPathOfLink('/work/app/server.go:42:7')).toEqual({ path: '/work/app/server.go', line: 42 })
    expect(localPathOfLink('/work/app/server.go#L42-L50')).toEqual({ path: '/work/app/server.go', line: 42 })
  })

  it('reads nothing from a web address, a relative link or a protocol-relative one', () => {
    expect(localPathOfLink('https://example.com/work/notes.md')).toBeNull()
    expect(localPathOfLink('docs/notes.md')).toBeNull()
    expect(localPathOfLink('//example.com/notes.md')).toBeNull()
    expect(localPathOfLink('')).toBeNull()
  })

  it('reads nothing from a malformed escape', () => {
    expect(localPathOfLink('/work/%E0%A4%A.md')).toBeNull()
  })
})

describe('sessionFileAtLocalPath', () => {
  const shownOf = (file: SessionFile) => ({ file })
  const archive = sharedFile({
    file_id: 'file_000050',
    filename: 'fitting.zip',
    media_type: 'application/zip',
    path: '/srv/session-files/br_1700000000000000001/file_000050/fitting.zip',
    source_path: '/tmp/renders/fitting.zip',
    created_at: '2026-11-17T10:00:00Z',
  })
  const archiveAgain = sharedFile({
    ...archive,
    file_id: 'file_000051',
    path: '/srv/session-files/br_1700000000000000001/file_000051/fitting.zip',
    created_at: '2026-11-17T12:00:00Z',
  })
  const shared = [shownOf(sharedFile()), shownOf(archive), shownOf(archiveAgain)]

  it("finds the file by the copy the server made for the agent, which names one record", () => {
    expect(sessionFileAtLocalPath(shared, archive.path, null)?.file.file_id).toBe('file_000050')
    expect(sessionFileAtLocalPath(shared, archiveAgain.path, '2026-11-17T09:00:00Z')?.file.file_id).toBe('file_000051')
  })

  it('finds the file by where it was shared from: the newest shared no later than the message', () => {
    expect(sessionFileAtLocalPath(shared, '/tmp/renders/fitting.zip', '2026-11-17T11:00:00Z')?.file.file_id).toBe('file_000050')
    expect(sessionFileAtLocalPath(shared, '/tmp/renders/fitting.zip', '2026-11-17T13:00:00Z')?.file.file_id).toBe('file_000051')
  })

  it('takes the newest when the message has no time or came before every share', () => {
    expect(sessionFileAtLocalPath(shared, '/tmp/renders/fitting.zip', null)?.file.file_id).toBe('file_000051')
    expect(sessionFileAtLocalPath(shared, '/tmp/renders/fitting.zip', '2026-11-17T08:00:00Z')?.file.file_id).toBe('file_000051')
  })

  it('never matches on the file name alone, or a file with no recorded origin', () => {
    expect(sessionFileAtLocalPath(shared, '/elsewhere/fitting.zip', null)).toBeNull()
    expect(sessionFileAtLocalPath(shared, '/elsewhere/hood.png', null)).toBeNull()
    expect(sessionFileAtLocalPath([], archive.path, null)).toBeNull()
  })
})

describe('sessionFileViewKind', () => {
  it('opens a web page in the sandboxed frame and a PDF in the reader', () => {
    expect(sessionFileViewKind('text/html', 'sample')).toBe('page')
    expect(sessionFileViewKind('text/html; charset=utf-8', 'sample')).toBe('page')
    expect(sessionFileViewKind('application/pdf', 'sample')).toBe('pdf')
  })

  it('opens only ZIP files named as viewers', () => {
    expect(sessionFileViewKind('application/zip', 'Viewer.zip')).toBe('archive')
    expect(sessionFileViewKind('application/zip', 'study-viewer.zip')).toBe('archive')
    expect(sessionFileViewKind('application/zip', 'reviewer.zip')).toBeNull()
    expect(sessionFileViewKind('application/zip', 'models.zip')).toBeNull()
  })

  it('opens a .glb in the 3D viewer, whatever type its machine gave it', () => {
    expect(sessionFileViewKind('model/gltf-binary', 'lamp')).toBe('model')
    expect(sessionFileViewKind('application/octet-stream', 'Lamp.GLB')).toBe('model')
    expect(sessionFileViewKind('application/octet-stream', 'lamp.gltf')).toBeNull()
  })

  it('offers only the download for anything else', () => {
    expect(sessionFileViewKind('application/zip', 'sample')).toBeNull()
    expect(sessionFileViewKind('image/svg+xml', 'sample')).toBeNull()
    expect(sessionFileViewKind('image/png', 'sample')).toBeNull()
  })
})
