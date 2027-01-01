import { describe, expect, it } from 'vitest'

import { replyAuthorName } from '../src/replyAuthorName'

describe('replyAuthorName', () => {
  const codex = { harness: 'codex', harnessLabel: 'Codex', sessionHarness: 'codex' }

  it('names the character when the session speaks as one', () => {
    expect(replyAuthorName({ ...codex, personaName: 'Pebble' })).toBe('Pebble')
  })

  it('names the harness when it speaks as none, by its label, its id, or neither', () => {
    expect(replyAuthorName({ ...codex, personaName: '' })).toBe('Codex')
    expect(replyAuthorName({ ...codex, personaName: undefined, harnessLabel: undefined })).toBe('codex')
    expect(replyAuthorName({ personaName: undefined, harness: undefined, harnessLabel: undefined, sessionHarness: undefined })).toBe('assistant')
  })

  it('says which harness wrote a reply before a handoff', () => {
    expect(replyAuthorName({ ...codex, personaName: 'Pebble', sessionHarness: 'claude_code' })).toBe('Pebble (Codex)')
    expect(replyAuthorName({ ...codex, personaName: '', sessionHarness: 'claude_code' })).toBe('Codex')
  })
})
