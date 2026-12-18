import { describe, expect, it } from 'vitest'
import type { SessionSummary } from '@kayushkin/chat-core'
import { showSessionInSidebar, sidebarSessionGroups } from '../src/components/chat/sidebarSessions'

const options = { hideArchived: false, hideSubagents: false }
const spare = {
  sessionId: 'br_spare',
  purpose: 'voice',
  displayName: 'Voice: ready for speech',
  folderName: '',
  state: 'idle',
} as SessionSummary

describe('voice sessions in the chat sidebar', () => {
  it('shows the same session as soon as voice intake gives it the spoken words', () => {
    const conversation = { ...spare, displayName: 'Read my reminders' }
    expect(sidebarSessionGroups([{ folder: '', sessions: [spare] }], options)).toEqual([])
    const afterSpeech = [{ folder: '', sessions: [conversation] }]
    expect(sidebarSessionGroups(afterSpeech, options)).toEqual(afterSpeech)
    expect(showSessionInSidebar(spare, options)).toBe(false)
    expect(showSessionInSidebar(conversation, options)).toBe(true)
  })

  it('keeps chats with the same name and voice conversations with a longer title', () => {
    const chat = { ...spare, sessionId: 'br_chat', purpose: 'chat' }
    const voice = { ...spare, sessionId: 'br_voice', displayName: 'Voice: ready for speech therapy' }
    const group = { folder: '', sessions: [chat, { ...spare, state: 'aborted' }, voice] }
    expect(sidebarSessionGroups([group], options)).toEqual([{ folder: '', sessions: [chat, voice] }])
    expect(group.sessions).toHaveLength(3)
  })

  it('omits expired spares even when the reader shows archived conversations', () => {
    const expired = { ...spare, state: 'completed', folderName: 'Archive' }
    const group = { folder: 'Archive', sessions: [expired] }
    expect(sidebarSessionGroups([group], options)).toEqual([{ folder: 'Archive', sessions: [] }])
    expect(sidebarSessionGroups([group], { ...options, hideArchived: true })).toEqual([])
  })
})
