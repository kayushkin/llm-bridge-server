import { describe, expect, it } from 'vitest'
import { HERALD_MARK, isHeraldSession, sessionNameWithHeraldMark } from '../src/heraldSessions'

describe('a session name as one line of text', () => {
  it('puts the mark before a herald and leaves any other name alone', () => {
    expect(
      sessionNameWithHeraldMark({ sessionId: 'herald-1797262200696414986', type: 'herald', purpose: 'herald', displayName: 'Rent reminder' }),
    ).toBe(`${HERALD_MARK} Rent reminder`)
    expect(
      sessionNameWithHeraldMark({ sessionId: 'br_1797281991048765016', type: 'interactive', purpose: 'chat', displayName: 'Rent reminder' }),
    ).toBe('Rent reminder')
  })

  it('calls a session with no name by its id', () => {
    expect(
      sessionNameWithHeraldMark({ sessionId: 'herald-1797262200696414986', type: 'herald', purpose: 'herald', displayName: '' }),
    ).toBe(`${HERALD_MARK} herald-1797262200696414986`)
  })
})

describe('which sessions are heralds', () => {
  it('takes the stored type, the stored purpose or the id prefix, any one of them', () => {
    expect(isHeraldSession({ sessionId: 'herald-1797262200696414986', type: 'herald', purpose: 'herald' })).toBe(true)
    expect(isHeraldSession({ sessionId: 'br_1797281991048765016', type: 'herald', purpose: '' })).toBe(true)
    expect(isHeraldSession({ sessionId: 'br_1797281991048765016', type: 'autonomous', purpose: 'herald' })).toBe(true)
    expect(isHeraldSession({ sessionId: 'herald-approval-proposer-1797262200696414986', type: '', purpose: '' })).toBe(true)
  })

  it('leaves a chat, an autoworker and a session that only mentions heralds unmarked', () => {
    expect(isHeraldSession({ sessionId: 'br_1797281991048765016', type: 'interactive', purpose: 'chat' })).toBe(false)
    expect(isHeraldSession({ sessionId: 'autoworker-1797262200696414986', type: 'autonomous', purpose: 'autoworker' })).toBe(false)
    expect(isHeraldSession({ sessionId: 'br_herald-1797262200696414986', type: 'interactive', purpose: 'heralds' })).toBe(false)
  })
})
