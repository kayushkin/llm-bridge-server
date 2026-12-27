import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, createElement as h, StrictMode, type ContextType } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { parseHTML } from 'linkedom'
import { ChatContext, type SessionAction, type SessionFile } from '@kayushkin/chat-core'
import { SpanRow, UserTurnRow } from '../src/components/chat/TurnList'
import { SessionFilesContext } from '../src/components/chat/SessionFileChip'
import { SessionActionsContext } from '../src/components/chat/SessionActions'
import { placeUserAttachments, type RenderItem } from '../src/transcriptRows'
import { messageWithAttachedFiles } from '../src/sessionFileAttachments'

const ts = '2026-01-01T10:00:00Z'
function upload(file_id: string, filename: string, media_type: string): SessionFile {
  return { file_id, filename, media_type, shared_by: 'agent', session_id: 'br_1', size_bytes: 42,
    created_at: ts, source_path: '/mnt/data/' + filename, path: '/files/' + file_id + '/' + filename }
}
const video = upload('file_000001', 'clip.mp4', 'video/mp4')
const image = upload('file_000002', 'scene.png', 'image/png')
const archive = upload('file_000003', 'source.zip', 'application/zip')
const revision = upload('file_000004', 'scene.png', 'image/png')
const shared = new Map([video, image, archive, revision].map(file => [file.file_id, { file, personName: null }]))
const chat = { api: { sessionFileContentUrl: (session: string, id: string) => `/sessions/${session}/files/${id}/content` } } as ContextType<typeof ChatContext>

let root: Root
beforeEach(() => {
  const { window } = parseHTML('<html><body><main></main></body></html>')
  vi.stubGlobal('window', window)
  vi.stubGlobal('document', window.document)
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  root = createRoot(document.querySelector('main')!)
})
afterEach(() => {
  act(() => root.unmount())
  vi.unstubAllGlobals()
})

function render(files: SessionFile[], prose: string, markdown = true) {
  const items: RenderItem[] = files.map((file, index) => ({
    kind: 'file', key: String(index), ts, file, sharedByAgent: true, actor: 'assistant',
  }))
  items.push({ kind: 'assistant', key: 'answer', ts, prose,
    steps: [{ kind: 'reasoning', text: video.file_id }, { kind: 'narration', text: image.file_id }],
    errors: [], entryIds: ['answer'] })
  renderItems(items, markdown)
}

function renderItems(items: RenderItem[], markdown = true, placedInProse = new Set<string>()) {
  const reply = h(SpanRow, { rowKey: 'reply', segments: [{ turnId: 'turn', ts, notification: null, items }],
    agentName: 'assistant', streaming: false, markdown, sourceNamesForEntries: () => [], onActivateSessionRef: () => {} })
  act(() => root.render(h(StrictMode, null, h(ChatContext.Provider, { value: chat },
    h(SessionActionsContext.Provider, { value: { newest: new Map(), placedInProse } },
      h(SessionFilesContext.Provider, { value: shared }, reply))))))
}

function chips(file: SessionFile) {
  return document.querySelectorAll(`[data-ref-kind="session-file"][data-ref-id="${file.file_id}"]`)
}

it.each(['**plain prompt**', ''])('shows a clickable chip and preview inside the user message %j', draft => {
  const file: SessionFile = { ...image, shared_by: 'user' }
  const text = messageWithAttachedFiles(draft, [file])
  const { rows } = placeUserAttachments([
    { kind: 'file', key: 'share', item: { kind: 'file', key: 'share', ts, file, sharedByAgent: false, actor: 'User' } },
    { kind: 'user', key: 'sent', item: { kind: 'user', key: 'sent', ts, text, entryIds: ['sent'], actor: 'User' } },
  ], file.session_id)
  expect(rows).toHaveLength(1)
  if (rows[0].kind !== 'user') throw new Error('missing user row')
  const message = h(UserTurnRow, { item: rows[0].item, sourceNames: [], markdown: true, onActivateSessionRef: () => {} })
  act(() => root.render(h(ChatContext.Provider, { value: chat }, message)))
  expect(document.querySelector('.bc-turns-text')?.textContent ?? '').toBe(draft)
  expect(document.body.textContent).not.toContain(file.path)
  expect(document.body.textContent).not.toContain('Attached file:')
  expect(chips(file)).toHaveLength(1)
  expect(chips(file)[0].querySelector('button')?.textContent).toContain(file.filename)
  expect(document.querySelectorAll('.bc-turns-user .bc-image-thumb')).toHaveLength(1)
})

it('joins steps across files and actions placed in the answer and splits it again for visible cards', () => {
  const update = (text: string, prose = ''): RenderItem => ({
    kind: 'assistant', key: text, ts, steps: [{ kind: 'narration', text }], prose, errors: [], entryIds: [text],
  })
  const action: SessionAction = { action_id: 'session_action_000001', session_id: 'br_1',
    offer: { type: 'deploy', label: 'Deploy', repo_id: 12 }, state: 'offered', command: 'deploy', offered_at: ts }
  const items = (prose: string): RenderItem[] => [
    update('First'),
    { kind: 'action', key: 'offer', ts, action },
    update('Second'),
    { kind: 'file', key: 'image', ts, file: image, sharedByAgent: true, actor: 'assistant' },
    update('Third'),
    { kind: 'action', key: 'run', ts, action: { ...action, state: 'running' } },
    update('Fourth', prose),
  ]
  const groups = () => Array.from(document.querySelectorAll('.bc-turns-aside-steps'), box => Array.from(box.querySelectorAll('.bc-turns-step'), el => el.textContent))
  renderItems(items('See file_000002'), true, new Set([action.action_id]))
  expect(groups()).toEqual([['First', 'Second', 'Third', 'Fourth']])
  expect(document.querySelector('summary')?.textContent).toContain('Narration · 4 steps')
  expect(chips(image)).toHaveLength(1)
  expect(document.querySelector('.bc-turns-md .bc-image-thumb')).toBeTruthy()
  renderItems(items('Finished.'))
  expect(groups()).toEqual([['First'], ['Second'], ['Third', 'Fourth']])
  expect(document.querySelectorAll('.bc-session-action-button')).toHaveLength(1)
  expect(chips(image)).toHaveLength(1)
})

it('shows the video once where the answer names it, and restores the upload if the mention goes away', () => {
  render([video], 'Here is the check. file_000001')
  expect(chips(video)).toHaveLength(1)
  expect(document.querySelectorAll('video')).toHaveLength(1)
  expect(document.querySelector('.bc-turns-md video')).toBeTruthy()
  render([video], 'Here is the check.')
  expect(chips(video)).toHaveLength(1)
  expect(document.querySelector('.bc-shared-file video')).toBeTruthy()
})

it('recognizes one image across an embed, a filename, a link and an id', () => {
  render([image], '![The scene](sandbox:/mnt/data/scene.png) `scene.png` [Full size](/mnt/data/scene.png) file_000002')
  expect(chips(image)).toHaveLength(1)
  expect(document.querySelectorAll('.bc-image-thumb')).toHaveLength(1)
  expect(document.querySelector('.bc-shared-file-caption')?.textContent).toBe('The scene')
  expect(document.body.textContent).toContain('Full size')
})

it('keeps an unmentioned upload and gives a linked archive just one chip with its label', () => {
  render([video, archive], '[Source and tests](sandbox:/mnt/data/source.zip)')
  expect(chips(video)).toHaveLength(1)
  expect(chips(archive)).toHaveLength(1)
  expect(chips(archive)[0].textContent).toContain('Source and tests')
  expect(document.querySelector('video')).toBeTruthy()
})

it('leaves the attachment visible for literal text, code fences and hidden notes', () => {
  render([image], 'file_000002', false)
  expect(chips(image)).toHaveLength(1)
  render([image], '~~~\nfile_000002\n~~~')
  expect(chips(image)).toHaveLength(1)
  expect(document.querySelector('.bc-image-thumb')).toBeTruthy()
})

it('keeps a group of distinct images, even if their names match, and drops a repeated upload event', () => {
  render([image, image, revision], 'Two versions.')
  expect(chips(image)).toHaveLength(1)
  expect(chips(revision)).toHaveLength(1)
  expect(document.querySelectorAll('.bc-image-grid-tile')).toHaveLength(2)
  render([image, revision], 'Here is the first. file_000002')
  expect(chips(image)).toHaveLength(1)
  expect(chips(revision)).toHaveLength(1)
  expect(document.querySelectorAll('.bc-image-thumb')).toHaveLength(2)
})

it('keeps a reference to an older video compact and lets the next mention take over', () => {
  render([], 'file_000001 and [Replay](/mnt/data/clip.mp4)')
  expect(chips(video)).toHaveLength(1)
  expect(document.querySelector('video')).toBeNull()
  render([], '[Replay](/mnt/data/clip.mp4)')
  expect(chips(video)).toHaveLength(1)
  expect(chips(video)[0].textContent).toContain('Replay')
})
