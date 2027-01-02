import { describe, expect, it } from 'vitest'
import { chatHasOpenItems, expectedTrayRoom, noteChatsWithOpenItems, parseTrayRooms, withTrayRoom } from '../src/trayRoom'

describe('the room held for a tray that has not loaded', () => {
  it('is none when nothing says the chat has a tray', () => {
    expect(expectedTrayRoom({ hasOpenItems: null, rememberedHeightPixels: null, hidden: true })).toBe('none')
    expect(expectedTrayRoom({ hasOpenItems: null, rememberedHeightPixels: 0, hidden: true })).toBe('none')
  })

  it('is one line for a hidden tray, whatever height it was remembered at', () => {
    expect(expectedTrayRoom({ hasOpenItems: null, rememberedHeightPixels: 34, hidden: true })).toBe('line')
    expect(expectedTrayRoom({ hasOpenItems: null, rememberedHeightPixels: 310, hidden: true })).toBe('line')
  })

  it('is the remembered height for a tray left open', () => {
    expect(expectedTrayRoom({ hasOpenItems: true, rememberedHeightPixels: 310, hidden: false })).toBe(310)
  })

  it('follows the list of open items over the memory, both ways', () => {
    expect(expectedTrayRoom({ hasOpenItems: true, rememberedHeightPixels: 0, hidden: true })).toBe('line')
    expect(expectedTrayRoom({ hasOpenItems: true, rememberedHeightPixels: null, hidden: false })).toBe('line')
    expect(expectedTrayRoom({ hasOpenItems: false, rememberedHeightPixels: 34, hidden: true })).toBe('none')
  })
})

describe('the chats with open items', () => {
  it('are known per client, and unknown before a list is noted', () => {
    const thisServer = {}
    const connectedServer = {}
    expect(chatHasOpenItems(thisServer, 'br_1')).toBeNull()
    noteChatsWithOpenItems(thisServer, new Set(['br_1']))
    expect(chatHasOpenItems(thisServer, 'br_1')).toBe(true)
    expect(chatHasOpenItems(thisServer, 'br_2')).toBe(false)
    expect(chatHasOpenItems(connectedServer, 'br_1')).toBeNull()
  })
})

describe('the remembered heights', () => {
  it('drop what is not a row of the list', () => {
    expect(parseTrayRooms(null)).toEqual([])
    expect(parseTrayRooms('{')).toEqual([])
    expect(parseTrayRooms('{"sessionId":"br_1"}')).toEqual([])
    const good = { sessionId: 'br_1', heightPixels: 34 }
    const stored = [good, null, { sessionId: '', heightPixels: 1 }, { sessionId: 'br_2' }, { sessionId: 'br_3', heightPixels: -1 }]
    expect(parseTrayRooms(JSON.stringify(stored))).toEqual([good])
  })

  it('keep one row a chat, the newest last, and forget the oldest past the limit', () => {
    const rooms = ['a', 'b', 'c'].map((sessionId) => ({ sessionId, heightPixels: 34 }))
    expect(withTrayRoom(rooms, { sessionId: 'a', heightPixels: 0 }, 3)).toEqual([rooms[1], rooms[2], { sessionId: 'a', heightPixels: 0 }])
    expect(withTrayRoom(rooms, { sessionId: 'd', heightPixels: 34 }, 3).map((room) => room.sessionId)).toEqual(['b', 'c', 'd'])
  })
})
