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
    expect(sidebarSessionGroups([{ folder: '', sessions: [spare] }], options, null)).toEqual([])
    const afterSpeech = [{ folder: '', sessions: [conversation] }]
    expect(sidebarSessionGroups(afterSpeech, options, null)).toEqual(afterSpeech)
    expect(showSessionInSidebar(spare, options)).toBe(false)
    expect(showSessionInSidebar(conversation, options)).toBe(true)
  })

  it('keeps chats with the same name and voice conversations with a longer title', () => {
    const chat = { ...spare, sessionId: 'br_chat', purpose: 'chat' }
    const voice = { ...spare, sessionId: 'br_voice', displayName: 'Voice: ready for speech therapy' }
    const group = { folder: '', sessions: [chat, { ...spare, state: 'aborted' }, voice] }
    expect(sidebarSessionGroups([group], options, null)).toEqual([{ folder: '', sessions: [chat, voice] }])
    expect(group.sessions).toHaveLength(3)
  })

  it('omits expired spares even when the reader shows archived conversations', () => {
    const expired = { ...spare, state: 'completed', folderName: 'Archive' }
    const group = { folder: 'Archive', sessions: [expired] }
    expect(sidebarSessionGroups([group], options, null)).toEqual([{ folder: 'Archive', sessions: [] }])
    expect(sidebarSessionGroups([group], { ...options, hideArchived: true }, null)).toEqual([])
  })
})

describe('the session drawn as the pinned row', () => {
  const home = { ...spare, sessionId: 'br_home', purpose: 'chat', displayName: 'Claxon' }
  const replacedHome = { ...home, sessionId: 'br_replaced_home' }
  const groups = [{ folder: '', sessions: [home, replacedHome] }, { folder: 'Work', sessions: [] }]

  it('is left out by its id, so a chat with the same name keeps its row', () => {
    expect(sidebarSessionGroups(groups, options, 'br_home')).toEqual([
      { folder: '', sessions: [replacedHome] },
      { folder: 'Work', sessions: [] },
    ])
  })

  it('stays in the list while no pinned row stands for it', () => {
    expect(sidebarSessionGroups(groups, options, null)).toEqual(groups)
  })

  it('leaves no empty unfiled group behind', () => {
    expect(sidebarSessionGroups([{ folder: '', sessions: [home] }], options, 'br_home')).toEqual([])
  })
})
