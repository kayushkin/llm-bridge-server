import { describe, expect, it } from 'vitest'
import {
  chatConnectedServerSessionAddress, chatConversationAddress, chatProjectAddress, chatSessionAddress, chatTeamAddress, chatWorkGraphAddress,
} from '../src/chatAddresses'

describe('the chat addresses', () => {
  it('names a session, a project, a team, the work graph and a conversation as the chat reads them', () => {
    expect(chatSessionAddress('/', 'br_1')).toBe('/?session=br_1')
    expect(chatProjectAddress('/chat', 'project_000001')).toBe('/chat?view=projects&project=project_000001')
    expect(chatProjectAddress('/chat', null)).toBe('/chat?view=projects')
    expect(chatTeamAddress('/chat', 'br_1')).toBe('/chat?view=team&lead=br_1')
    expect(chatWorkGraphAddress('/chat')).toBe('/chat?view=work-graph')
    expect(chatConversationAddress('/chat', '!a:b')).toBe('/chat?view=conversation&room=%21a%3Ab')
  })

  it("names a connected server's session with the view that reads it", () => {
    expect(chatConnectedServerSessionAddress('/chat', { connectionId: 'peer_connection_000001', sessionId: 'br_1' }))
      .toBe('/chat?view=connected-server&server=peer_connection_000001&server_session=br_1')
  })

  it('has no address on a host that routes no chat', () => {
    expect(chatSessionAddress('', 'br_1')).toBeNull()
    expect(chatProjectAddress('', null)).toBeNull()
    expect(chatTeamAddress('', 'br_1')).toBeNull()
    expect(chatWorkGraphAddress('')).toBeNull()
    expect(chatConversationAddress('', '!a:b')).toBeNull()
    expect(chatConnectedServerSessionAddress('', { connectionId: 'c', sessionId: 's' })).toBeNull()
  })
})
