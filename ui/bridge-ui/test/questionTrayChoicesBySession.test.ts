import { describe, expect, it } from 'vitest'
import {
  parseQuestionTrayChoicesBySession,
  questionTrayChoicesOfSession,
  withQuestionTrayChoice,
} from '../src/questionTrayChoicesBySession'

describe('parseQuestionTrayChoicesBySession', () => {
  it('reads the stored list', () => {
    expect(
      parseQuestionTrayChoicesBySession(
        '[{"sessionId":"br_1","trayShown":true},{"sessionId":"br_2","trayShown":false,"noticesFolded":true}]',
      ),
    ).toEqual([
      { sessionId: 'br_1', trayShown: true },
      { sessionId: 'br_2', trayShown: false, noticesFolded: true },
    ])
  })

  it('reads nothing stored, and anything that is not a list, as no choices', () => {
    expect(parseQuestionTrayChoicesBySession(null)).toEqual([])
    expect(parseQuestionTrayChoicesBySession('')).toEqual([])
    expect(parseQuestionTrayChoicesBySession('not json')).toEqual([])
    expect(parseQuestionTrayChoicesBySession('{"br_1":{"trayShown":true}}')).toEqual([])
  })

  it('drops a row with no session id, and a field that is not a choice', () => {
    expect(
      parseQuestionTrayChoicesBySession(
        '[7,null,{"trayShown":true},{"sessionId":""},{"sessionId":"br_1","trayShown":"yes","remarksFolded":false,"extra":1}]',
      ),
    ).toEqual([{ sessionId: 'br_1', remarksFolded: false }])
  })

  it('keeps the later of two rows for one chat, in the later row’s place', () => {
    expect(
      parseQuestionTrayChoicesBySession(
        '[{"sessionId":"br_1","trayShown":true},{"sessionId":"br_2"},{"sessionId":"br_1","trayShown":false}]',
      ),
    ).toEqual([{ sessionId: 'br_2' }, { sessionId: 'br_1', trayShown: false }])
  })
})

describe('questionTrayChoicesOfSession', () => {
  const stored = [
    { sessionId: 'br_1', trayShown: true, looseEndsFolded: false },
    { sessionId: 'br_2', trayShown: false },
  ]

  it('answers one chat’s choices, without its id', () => {
    expect(questionTrayChoicesOfSession(stored, 'br_1')).toEqual({ trayShown: true, looseEndsFolded: false })
  })

  it('answers no choices for a chat nobody touched, so one chat’s Show opens no other', () => {
    expect(questionTrayChoicesOfSession(stored, 'br_3')).toEqual({})
    expect(questionTrayChoicesOfSession(stored, 'br_2').trayShown).toBe(false)
  })
})

describe('withQuestionTrayChoice', () => {
  it('adds a chat last', () => {
    expect(withQuestionTrayChoice([{ sessionId: 'br_1', trayShown: true }], 'br_2', { trayShown: true })).toEqual([
      { sessionId: 'br_1', trayShown: true },
      { sessionId: 'br_2', trayShown: true },
    ])
  })

  it('lays a click over what the chat had, and moves the chat last', () => {
    const before = [
      { sessionId: 'br_1', trayShown: true },
      { sessionId: 'br_2', trayShown: true },
    ]
    expect(withQuestionTrayChoice(before, 'br_1', { noticesFolded: true })).toEqual([
      { sessionId: 'br_2', trayShown: true },
      { sessionId: 'br_1', trayShown: true, noticesFolded: true },
    ])
    expect(withQuestionTrayChoice(before, 'br_1', { trayShown: false })).toEqual([
      { sessionId: 'br_2', trayShown: true },
      { sessionId: 'br_1', trayShown: false },
    ])
  })

  it('leaves the list it was given as it was', () => {
    const before = [{ sessionId: 'br_1', trayShown: true }]
    withQuestionTrayChoice(before, 'br_1', { trayShown: false })
    expect(before).toEqual([{ sessionId: 'br_1', trayShown: true }])
  })

  it('forgets the chats touched longest ago past the limit', () => {
    const before = [
      { sessionId: 'br_1', trayShown: true },
      { sessionId: 'br_2', trayShown: true },
    ]
    expect(withQuestionTrayChoice(before, 'br_3', { trayShown: true }, 2)).toEqual([
      { sessionId: 'br_2', trayShown: true },
      { sessionId: 'br_3', trayShown: true },
    ])
    // A chat already in the list takes no new place, so nothing is forgotten.
    expect(withQuestionTrayChoice(before, 'br_1', { trayShown: false }, 2)).toEqual([
      { sessionId: 'br_2', trayShown: true },
      { sessionId: 'br_1', trayShown: false },
    ])
  })
})
