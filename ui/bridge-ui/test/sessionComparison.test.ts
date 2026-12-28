import { describe, expect, it } from 'vitest'
import type { SessionFile } from '@kayushkin/chat-core'
import type { GalleryImage } from '../src/components/chat/ImageGallery'
import {
  comparisonItems, comparisonKindOf, comparisonMention, kindsIn, matchingItems, openingSides, steppedKey,
} from '../src/sessionComparison'

function sharedFile(id: string, filename: string, mediaType: string, minute: number): SessionFile {
  return {
    file_id: id, session_id: 'br_1700000000000000001', filename, media_type: mediaType, size_bytes: 2048, shared_by: 'agent',
    path: `/srv/session-files/${id}/${filename}`, created_at: `2026-11-17T10:${String(minute).padStart(2, '0')}:00Z`,
  }
}
const pictureOf = (file: SessionFile): GalleryImage => ({
  key: `file:${file.file_id}`, src: `/content/${file.file_id}`, name: file.filename, sharedFile: file, fileId: file.file_id, sharedAt: file.created_at,
})
const files = [
  sharedFile('file_000001', 'hood.png', 'image/png', 1),
  sharedFile('file_000002', 'hood.glb', 'application/octet-stream', 5),
  sharedFile('file_000003', 'hood.png', 'image/png', 9),
  sharedFile('file_000004', 'study.html', 'text/html', 12),
]
const list = (images: GalleryImage[] = []) => comparisonItems(files, images, pictureOf)
const keys = (items: { key: string }[]) => items.map((item) => item.key)

describe('what the side-by-side view lists', () => {
  it('puts the most recently posted first, whatever kind it is', () => {
    expect(keys(list())).toEqual(['file_000004', 'file:file_000003', 'file_000002', 'file:file_000001'])
  })

  it('puts an image a tool answered with where its time falls, and a shared picture only once', () => {
    const toolImage: GalleryImage = { key: 'tool:e1:0', src: 'data:image/png;base64,AA', name: 'Read image 1', toolResultAt: '2026-11-17T03:07:00-07:00' }
    expect(keys(list([pictureOf(files[0]!), toolImage]))).toEqual([
      'file_000004', 'file:file_000003', 'tool:e1:0', 'file_000002', 'file:file_000001',
    ])
  })

  it('keeps the posting order of things posted at one moment', () => {
    const together = ['a', 'b', 'c'].map((id) => sharedFile(id, `${id}.html`, 'text/html', 3))
    expect(keys(comparisonItems(together, [], pictureOf))).toEqual(['c', 'b', 'a'])
  })

  it('knows a kind by type, and a model by name when its type says nothing', () => {
    expect(files.map(comparisonKindOf)).toEqual(['picture', 'model', 'picture', 'page'])
    expect(comparisonKindOf(sharedFile('f', 'notes.md', 'text/plain', 0))).toBe('document')
    expect(comparisonKindOf(sharedFile('f', 'paper.pdf', 'application/pdf', 0))).toBe('document')
    expect(comparisonKindOf(sharedFile('f', 'run.webm', 'video/webm', 0))).toBe('video')
    expect(comparisonKindOf(sharedFile('f', 'parts.zip', 'application/zip', 0))).toBe('other')
    expect(kindsIn(list())).toEqual(['picture', 'model', 'page'])
  })

  it('finds by every word of the name or by the file id, within a kind', () => {
    expect(keys(matchingItems(list(), 'png hood', null))).toEqual(['file:file_000003', 'file:file_000001'])
    expect(keys(matchingItems(list(), 'file_000002', null))).toEqual(['file_000002'])
    expect(keys(matchingItems(list(), 'hood', 'model'))).toEqual(['file_000002'])
  })
})

describe('what the two sides open on', () => {
  it('puts the version before on the left of the one opened', () => {
    expect(openingSides(list(), 'file:file_000003')).toEqual({ left: 'file:file_000001', right: 'file:file_000003' })
  })

  it('takes the next newer of the kind when nothing older is', () => {
    expect(openingSides(list(), 'file:file_000001')).toEqual({ left: 'file:file_000001', right: 'file:file_000003' })
  })

  it('takes the nearest thing of any kind when it is the only one of its own', () => {
    expect(openingSides(list(), 'file_000004')).toEqual({ left: 'file:file_000003', right: 'file_000004' })
    expect(openingSides(list(), 'file_000002')).toEqual({ left: 'file:file_000001', right: 'file_000002' })
  })

  it('opens on the newest when nothing was opened', () => {
    expect(openingSides(list(), null)).toEqual({ left: 'file:file_000003', right: 'file_000004' })
  })

  it('leaves a side empty rather than show one thing twice, and both when nothing was posted', () => {
    expect(openingSides(list().slice(0, 1), null)).toEqual({ left: null, right: 'file_000004' })
    expect(openingSides([], null)).toEqual({ left: null, right: null })
  })
})

describe('moving a side through what was posted', () => {
  it('goes back and forward in time, passing over the other side', () => {
    expect(steppedKey(list(), 'file_000004', null, 'older')).toBe('file:file_000003')
    expect(steppedKey(list(), 'file_000004', 'file:file_000003', 'older')).toBe('file_000002')
    expect(steppedKey(list(), 'file:file_000001', 'file_000002', 'newer')).toBe('file:file_000003')
  })

  it('stops at the first and the last', () => {
    expect(steppedKey(list(), 'file_000004', null, 'newer')).toBeNull()
    expect(steppedKey(list(), 'file_000002', 'file:file_000001', 'older')).toBeNull()
    expect(steppedKey(list(), null, null, 'older')).toBeNull()
  })
})

it('names both by the ids the chat draws as chips', () => {
  const [page, picture] = list()
  expect(comparisonMention(picture!, page!)).toBe('Comparing file_000003 (left) with file_000004 (right): ')
})
