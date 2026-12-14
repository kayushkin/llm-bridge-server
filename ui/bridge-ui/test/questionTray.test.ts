import { describe, expect, it } from 'vitest'
import { answerTextOf, signalFromWire, type Signal, type SignalAnswerDraft } from '@kayushkin/chat-core'
import {
  answerAfterChoiceClick,
  answerAfterChoiceEdit,
  answerAfterEditUndone,
  answerDraftOf,
  answersToSend,
  clickOnChoiceSends,
  composerPlaceholderFor,
  composerTargetFor,
  EMPTY_TRAY_ANSWER,
  noticesInOrderRaised,
  pickedChoicesAsSent,
  questionAfter,
  questionIsAnswered,
  questionsInOrderAsked,
  questionsSkippedWith,
  questionsWithOwnBox,
  questionTakingNumberKeys,
  questionTrayViewFromStored,
  sectionIsFolded,
  sectionsHaveOwnSkip,
  skipFromHead,
  TRANSCRIPT_ROOM_LEFT_BY_TRAY_PIXELS,
  TRAY_BODY_MINIMUM_HEIGHT_PIXELS,
  trayBodyMaximumHeightPixels,
  trayButtonFor,
  trayHeadCounts,
  trayHiddenLineCounts,
  trayHiddenLineWords,
  trayIsHidden,
  whatIsBelowTheFold,
  wordsAfterComposerRetargets,
  type ComposerTarget,
  type TrayAnswer,
  type TrayWords,
} from '../src/questionTray'

function question(
  id: string,
  choices: string[],
  more: { requestId?: string; several?: boolean; createdAt?: string; title?: string } = {},
): Signal {
  return signalFromWire({
    id,
    session_id: 'br_a',
    kind: 'question',
    source: 'derived',
    surface: 'chat',
    title: more.title ?? `Question ${id}?`,
    options: choices.map((label) => ({ label, value: label })),
    state: 'open',
    created_at: more.createdAt ?? '2026-08-17T10:00:00Z',
    request_id: more.requestId ?? '',
    allow_multiple_options: more.several ?? false,
  })
}

function notice(id: string, createdAt: string): Signal {
  return signalFromWire({
    id,
    session_id: 'br_a',
    kind: 'notification',
    source: 'derived',
    surface: 'chat',
    title: `Notice ${id}`,
    state: 'open',
    created_at: createdAt,
  })
}

const picked = (...values: string[]): TrayAnswer => ({ ...EMPTY_TRAY_ANSWER, pickedOptionValues: values })
const typed = (words: string): TrayAnswer => ({ ...EMPTY_TRAY_ANSWER, words })
const NO_WORDS: TrayWords = { answersByQuestionId: {}, note: '' }
const MESSAGE: ComposerTarget = { kind: 'message' }
const NOTE: ComposerTarget = { kind: 'note' }
const forQuestion = (questionId: string, isItsOnlyAnswer = false): ComposerTarget => ({
  kind: 'question',
  questionId,
  isItsOnlyAnswer,
})
const texts = (drafts: Record<string, SignalAnswerDraft>): Record<string, string> =>
  Object.fromEntries(Object.entries(drafts).map(([id, draft]) => [id, answerTextOf(draft)]))

describe('the view and the order', () => {
  it('shows every question unless the stored view says one at a time', () => {
    expect(questionTrayViewFromStored(null)).toBe('all')
    expect(questionTrayViewFromStored('tabs')).toBe('all')
    expect(questionTrayViewFromStored('one_at_a_time')).toBe('one_at_a_time')
  })

  it('lists questions and notices oldest first, apart from each other', () => {
    const newestFirst = [
      question('q2', ['x'], { createdAt: '2026-08-17T10:00:03Z' }),
      notice('n2', '2026-08-17T10:00:02Z'),
      question('q1', ['x'], { createdAt: '2026-08-17T10:00:01Z' }),
      notice('n1', '2026-08-17T10:00:00Z'),
    ]
    expect(questionsInOrderAsked(newestFirst).map((signal) => signal.id)).toEqual(['q1', 'q2'])
    expect(noticesInOrderRaised(newestFirst).map((signal) => signal.id)).toEqual(['n1', 'n2'])
  })
})

describe('a click on a choice', () => {
  it('sends at once only for one pick-one question, and not when the person picks first', () => {
    const one = { questionCount: 1, questionTakesSeveralChoices: false, pickFirst: false }
    expect(clickOnChoiceSends(one)).toBe(true)
    expect(clickOnChoiceSends({ ...one, pickFirst: true })).toBe(false)
    expect(clickOnChoiceSends({ ...one, questionTakesSeveralChoices: true })).toBe(false)
    expect(clickOnChoiceSends({ ...one, questionCount: 2 })).toBe(false)
  })

  it('moves the pick on a pick-one question, and takes it back on a second click', () => {
    const first = answerAfterChoiceClick(EMPTY_TRAY_ANSWER, 'A', false)
    expect(first.pickedOptionValues).toEqual(['A'])
    expect(answerAfterChoiceClick(first, 'B', false).pickedOptionValues).toEqual(['B'])
    expect(answerAfterChoiceClick(first, 'A', false).pickedOptionValues).toEqual([])
  })

  it('toggles each choice of a pick-many question', () => {
    const two = answerAfterChoiceClick(answerAfterChoiceClick(EMPTY_TRAY_ANSWER, 'Lint', true), 'Unit tests', true)
    expect(two.pickedOptionValues).toEqual(['Lint', 'Unit tests'])
    expect(answerAfterChoiceClick(two, 'Lint', true).pickedOptionValues).toEqual(['Unit tests'])
  })

  it('sends picked choices in the order the question lists them', () => {
    const checks = question('q', ['Unit tests', 'Browser tests', 'Lint'], { several: true })
    expect(pickedChoicesAsSent(checks, picked('Lint', 'Unit tests'))).toEqual(['Unit tests', 'Lint'])
  })
})

describe('editing a choice', () => {
  const variant = question('q', ['Build A', 'Build B'])
  const [buildA, buildB] = variant.options as [Signal['options'][number], Signal['options'][number]]

  it('picks the choice and sends the edited words in its place', () => {
    const edited = answerAfterChoiceEdit(EMPTY_TRAY_ANSWER, buildA, ' Build A, but keep cost in the bar ', false)
    expect(edited.pickedOptionValues).toEqual(['Build A'])
    expect(pickedChoicesAsSent(variant, edited)).toEqual(['Build A, but keep cost in the bar'])
    expect(answerTextOf(answerDraftOf(variant, edited))).toBe('Build A, but keep cost in the bar')
  })

  it('moves the pick from another choice on a pick-one question', () => {
    const edited = answerAfterChoiceEdit(picked('Build B'), buildA, 'Build A, later', false)
    expect(pickedChoicesAsSent(variant, edited)).toEqual(['Build A, later'])
  })

  it('keeps the other picks of a pick-many question, and never unpicks', () => {
    const edited = answerAfterChoiceEdit(picked('Build B', 'Build A'), buildA, 'Build A, later', true)
    expect(pickedChoicesAsSent(variant, edited)).toEqual(['Build A, later', 'Build B'])
  })

  it('treats empty words, or the label unchanged, as no edit', () => {
    expect(answerAfterChoiceEdit(EMPTY_TRAY_ANSWER, buildA, '  ', false)).toEqual(picked('Build A'))
    expect(answerAfterChoiceEdit(EMPTY_TRAY_ANSWER, buildB, 'Build B', false)).toEqual(picked('Build B'))
    const editedThenCleared = answerAfterChoiceEdit(
      answerAfterChoiceEdit(EMPTY_TRAY_ANSWER, buildA, 'Build A, later', false),
      buildA,
      '',
      false,
    )
    expect(pickedChoicesAsSent(variant, editedThenCleared)).toEqual(['Build A'])
  })

  it('puts the choice back on undo, still picked', () => {
    const edited = answerAfterChoiceEdit(EMPTY_TRAY_ANSWER, buildA, 'Build A, later', false)
    const undone = answerAfterEditUndone(edited, 'Build A')
    expect(undone.pickedOptionValues).toEqual(['Build A'])
    expect(pickedChoicesAsSent(variant, undone)).toEqual(['Build A'])
  })
})

describe('whether a question is answered', () => {
  const variant = question('q', ['Build A'])
  it('counts a pick or typed words, and nothing else', () => {
    expect(questionIsAnswered(variant, undefined)).toBe(false)
    expect(questionIsAnswered(variant, typed('   '))).toBe(false)
    expect(questionIsAnswered(variant, picked('Build A'))).toBe(true)
    expect(questionIsAnswered(variant, typed('neither'))).toBe(true)
  })
})

describe('what the composer is for', () => {
  const choice = question('choice', ['Yes', 'No'])
  const open = question('open', [], { title: 'How should failures be reported?' })
  const openToo = question('open-too', [])
  const target = (questions: Signal[], view: 'all' | 'one_at_a_time' = 'all', currentQuestionId: string | null = null) =>
    composerTargetFor({ questions, view, currentQuestionId, trayIsOpen: true })

  it('is an ordinary message box with no question, or with the tray hidden', () => {
    expect(target([])).toEqual(MESSAGE)
    expect(composerTargetFor({ questions: [choice], view: 'all', currentQuestionId: null, trayIsOpen: false })).toEqual(
      MESSAGE,
    )
  })

  it('belongs to the one question waiting', () => {
    expect(target([choice])).toEqual(forQuestion('choice'))
    expect(target([open])).toEqual(forQuestion('open', true))
  })

  it('is the answer of the one question that has no choices, when all are shown', () => {
    expect(target([choice, open])).toEqual(forQuestion('open', true))
  })

  it('is a note for the whole reply when two or more have no choices, or none has', () => {
    expect(target([open, choice, openToo])).toEqual(NOTE)
    expect(target([choice, question('other', ['x'])])).toEqual(NOTE)
  })

  it('belongs to the question on screen, one at a time', () => {
    expect(target([choice, open, openToo], 'one_at_a_time', 'open')).toEqual(forQuestion('open', true))
    expect(target([choice, open], 'one_at_a_time', 'gone')).toEqual(forQuestion('choice'))
  })

  it('gives a box of its own to each question with no choices, only when two or more are shown', () => {
    expect(questionsWithOwnBox([open, choice, openToo], 'all')).toEqual(['open', 'open-too'])
    expect(questionsWithOwnBox([open, choice], 'all')).toEqual([])
    expect(questionsWithOwnBox([open, openToo], 'one_at_a_time')).toEqual([])
    expect(questionsWithOwnBox([open], 'all')).toEqual([])
  })

  it('says in the empty composer what the words are for', () => {
    expect(composerPlaceholderFor(MESSAGE, [], 'all')).toBeNull()
    expect(composerPlaceholderFor(NOTE, [choice, open, openToo], 'all')).toBe('Add a note for the whole reply (optional)…')
    expect(composerPlaceholderFor(forQuestion('choice'), [choice], 'all')).toBe(
      'Type words to send with your pick, or your own answer…',
    )
    expect(composerPlaceholderFor(forQuestion('open', true), [open], 'all')).toBe('Type your answer…')
    expect(composerPlaceholderFor(forQuestion('open', true), [choice, open], 'all')).toBe(
      'Answer to 2: how should failures be reported?…',
    )
    expect(composerPlaceholderFor(forQuestion('open', true), [choice, open], 'one_at_a_time')).toBe(
      'Type your answer to this question…',
    )
    expect(composerPlaceholderFor(forQuestion('choice'), [choice, open], 'one_at_a_time')).toBe(
      'Add words for this question (optional)…',
    )
  })
})

describe('where typed words go when the composer changes what it is for', () => {
  it('puts the words away under the old question and brings up the new one\'s', () => {
    const held: TrayWords = { answersByQuestionId: { second: typed('kept for the second') }, note: '' }
    const moved = wordsAfterComposerRetargets({
      words: held,
      from: forQuestion('first'),
      to: forQuestion('second'),
      composerText: 'typed for the first',
    })
    expect(moved.composerText).toBe('kept for the second')
    expect(moved.words.answersByQuestionId.first?.words).toBe('typed for the first')
    expect(moved.words.answersByQuestionId.second?.words).toBe('')
  })

  it('keeps each tab\'s words through a round trip', () => {
    const there = wordsAfterComposerRetargets({
      words: NO_WORDS,
      from: forQuestion('first'),
      to: forQuestion('second'),
      composerText: 'one',
    })
    const back = wordsAfterComposerRetargets({
      words: there.words,
      from: forQuestion('second'),
      to: forQuestion('first'),
      composerText: 'two',
    })
    expect(back.composerText).toBe('one')
    expect(back.words.answersByQuestionId.second?.words).toBe('two')
  })

  it('moves a question\'s words to the note and back when the view is switched', () => {
    const toNote = wordsAfterComposerRetargets({
      words: NO_WORDS,
      from: forQuestion('first'),
      to: NOTE,
      composerText: 'for the first',
    })
    expect(toNote.composerText).toBe('')
    expect(toNote.words.answersByQuestionId.first?.words).toBe('for the first')
  })

  it('leaves the composer alone when the tray is hidden, so the words can go as a plain message', () => {
    const hidden = wordsAfterComposerRetargets({
      words: NO_WORDS,
      from: forQuestion('first'),
      to: MESSAGE,
      composerText: 'a plain message',
    })
    expect(hidden).toEqual({ words: NO_WORDS, composerText: 'a plain message' })
  })

  it('keeps the composer text when the tray is shown again, after what was put away', () => {
    const shown = wordsAfterComposerRetargets({
      words: { answersByQuestionId: { first: typed('put away') }, note: '' },
      from: MESSAGE,
      to: forQuestion('first'),
      composerText: 'typed while hidden',
    })
    expect(shown.composerText).toBe('put away\n\ntyped while hidden')
    expect(shown.words.answersByQuestionId.first?.words).toBe('')
  })

  it('changes nothing when the target is the same', () => {
    const same = wordsAfterComposerRetargets({
      words: NO_WORDS,
      from: forQuestion('first'),
      to: forQuestion('first', true),
      composerText: 'still here',
    })
    expect(same).toEqual({ words: NO_WORDS, composerText: 'still here' })
  })
})

describe('what is sent', () => {
  const database = question('database', ['Staging', 'Production'])
  const checks = question('checks', ['Unit tests', 'Browser tests', 'Lint'], { several: true })
  const failures = question('failures', [])

  it('sends a pick with the composer\'s words for the one question', () => {
    const drafts = answersToSend({
      questions: [database],
      words: { answersByQuestionId: { database: picked('Staging') }, note: '' },
      target: forQuestion('database'),
      composerText: ' but take a backup first ',
    })
    expect(texts(drafts)).toEqual({ database: 'Staging\n\nbut take a backup first' })
  })

  it('gives the composer\'s words to the question it is the answer of', () => {
    const drafts = answersToSend({
      questions: [database, checks, failures],
      words: { answersByQuestionId: { database: picked('Staging'), checks: picked('Lint', 'Unit tests') }, note: '' },
      target: forQuestion('failures', true),
      composerText: 'one line each',
    })
    expect(texts(drafts)).toEqual({ database: 'Staging', checks: 'Unit tests, Lint', failures: 'one line each' })
  })

  it('puts a note for the whole reply at the end of the last answer', () => {
    const drafts = answersToSend({
      questions: [failures, database],
      words: { answersByQuestionId: { failures: typed('one line each'), database: picked('Production') }, note: '' },
      target: NOTE,
      composerText: 'no rush',
    })
    expect(texts(drafts)).toEqual({ failures: 'one line each', database: 'Production\n\nno rush' })
  })

  it('sends a note that was put away when the view changed', () => {
    const drafts = answersToSend({
      questions: [database, checks],
      words: { answersByQuestionId: { database: picked('Staging'), checks: picked('Lint') }, note: 'put away earlier' },
      target: forQuestion('checks'),
      composerText: 'and this for the checks',
    })
    expect(texts(drafts)).toEqual({ database: 'Staging', checks: 'Lint\n\nand this for the checks\n\nput away earlier' })
  })

  it('sends words put away for a tab after that question\'s pick', () => {
    const drafts = answersToSend({
      questions: [database, failures],
      words: {
        answersByQuestionId: { database: { ...picked('Staging'), words: 'the copy from last night' } },
        note: '',
      },
      target: forQuestion('failures', true),
      composerText: 'stop at the first',
    })
    expect(texts(drafts)).toEqual({ database: 'Staging\n\nthe copy from last night', failures: 'stop at the first' })
  })

  it('sends nothing for a question with no answer, so the caller can refuse', () => {
    const drafts = answersToSend({ questions: [database, failures], words: NO_WORDS, target: MESSAGE, composerText: 'x' })
    expect(texts(drafts)).toEqual({ database: '', failures: '' })
  })
})

describe('the one button', () => {
  const first = question('first', ['x'])
  const second = question('second', ['x'])
  const third = question('third', [])
  const answered = (...ids: string[]): Record<string, SignalAnswerDraft> =>
    Object.fromEntries(ids.map((id) => [id, { pickedOptionValues: [], text: 'answer' }]))

  it('is Answer for one question, off until it has an answer', () => {
    const input = { questions: [first], view: 'all' as const, currentQuestionId: null }
    expect(trayButtonFor({ ...input, drafts: {} })).toEqual({ label: 'Answer', action: 'answer', enabled: false })
    expect(trayButtonFor({ ...input, drafts: answered('first') }).enabled).toBe(true)
  })

  it('is Answer all N for several, off until every one has an answer', () => {
    const input = { questions: [first, second, third], view: 'all' as const, currentQuestionId: null }
    expect(trayButtonFor({ ...input, drafts: answered('first', 'second') })).toEqual({
      label: 'Answer all 3',
      action: 'answer',
      enabled: false,
    })
    expect(trayButtonFor({ ...input, drafts: answered('first', 'second', 'third') }).enabled).toBe(true)
  })

  it('is Next until the last tab, one at a time', () => {
    const input = { questions: [first, second, third], view: 'one_at_a_time' as const }
    expect(trayButtonFor({ ...input, currentQuestionId: 'first', drafts: {} })).toEqual({
      label: 'Next →',
      action: 'next',
      enabled: false,
    })
    expect(trayButtonFor({ ...input, currentQuestionId: 'second', drafts: answered('second') })).toEqual({
      label: 'Next →',
      action: 'next',
      enabled: true,
    })
    expect(trayButtonFor({ ...input, currentQuestionId: 'third', drafts: answered('third') })).toEqual({
      label: 'Answer all 3',
      action: 'answer',
      enabled: false,
    })
  })

  it('moves Next to the first later question with no answer, else the next tab', () => {
    expect(questionAfter([first, second, third], 'first', answered('second'))).toBe('third')
    expect(questionAfter([first, second, third], 'first', answered('second', 'third'))).toBe('second')
    expect(questionAfter([first, second, third], 'third', {})).toBeNull()
  })

  it('gives the number keys to the only question on screen, when it has choices', () => {
    expect(questionTakingNumberKeys([first], 'all', null)?.id).toBe('first')
    expect(questionTakingNumberKeys([third], 'all', null)).toBeNull()
    expect(questionTakingNumberKeys([first, second], 'all', 'first')).toBeNull()
    expect(questionTakingNumberKeys([first, second], 'one_at_a_time', 'second')?.id).toBe('second')
    expect(questionTakingNumberKeys([first, third], 'one_at_a_time', 'third')).toBeNull()
  })
})

describe('skipping', () => {
  const lone = question('lone', ['x'])
  const asked = [question('a', ['x'], { requestId: 'r1' }), question('b', ['x'], { requestId: 'r1' })]

  it('closes the questions asked together as one', () => {
    expect(questionsSkippedWith([lone, ...asked], 'a')).toEqual(['a', 'b'])
    expect(questionsSkippedWith([lone, ...asked], 'lone')).toEqual(['lone'])
    expect(questionsSkippedWith([lone], 'gone')).toEqual([])
  })

  it('names what the head\'s Skip closes', () => {
    expect(skipFromHead([lone], 'all', null)).toEqual({ questionIds: ['lone'], label: 'Skip' })
    expect(skipFromHead([lone, ...asked], 'all', null)).toEqual({ questionIds: ['lone', 'a', 'b'], label: 'Skip all 3' })
    expect(skipFromHead([lone, ...asked], 'one_at_a_time', 'lone')).toEqual({
      questionIds: ['lone'],
      label: 'Skip this one',
    })
    expect(skipFromHead([lone, ...asked], 'one_at_a_time', 'b')).toEqual({
      questionIds: ['a', 'b'],
      label: 'Skip these 2',
    })
    expect(skipFromHead(asked, 'one_at_a_time', 'a')).toEqual({ questionIds: ['a', 'b'], label: 'Skip all 2' })
  })

  it('gives each section its own skip only when the questions shown were not all asked together', () => {
    expect(sectionsHaveOwnSkip([lone, ...asked], 'all')).toBe(true)
    expect(sectionsHaveOwnSkip(asked, 'all')).toBe(false)
    expect(sectionsHaveOwnSkip([lone, ...asked], 'one_at_a_time')).toBe(false)
    expect(sectionsHaveOwnSkip([lone], 'all')).toBe(false)
  })
})

describe('the head line, folds and hiding', () => {
  const none = { questions: 0, notices: 0, approvals: 0, looseEnds: 0, remarks: 0 }

  it('counts by kind, and says nothing for one lone question', () => {
    expect(trayHeadCounts({ ...none, questions: 1 })).toEqual([])
    expect(trayHeadCounts({ ...none, questions: 1, notices: 2 })).toEqual(['1 question', '2 notices'])
    expect(trayHeadCounts({ ...none, questions: 3, notices: 1, approvals: 1 })).toEqual(['1 approval', '3 questions', '1 notice'])
  })

  it('counts the loose ends and remarks the chat card shows, after what blocks the session', () => {
    expect(trayHeadCounts({ ...none, looseEnds: 1 })).toEqual(['1 loose end'])
    // a lone question beside a loose end is counted: the line holds two kinds
    expect(trayHeadCounts({ ...none, questions: 1, looseEnds: 2 })).toEqual(['1 question', '2 loose ends'])
    expect(trayHeadCounts({ questions: 2, notices: 1, approvals: 1, looseEnds: 3, remarks: 1 })).toEqual([
      '1 approval',
      '2 questions',
      '1 notice',
      '3 loose ends',
      '1 remark',
    ])
  })

  it('folds a section that blocks nothing beside a question, opens it alone, and obeys a click after that', () => {
    expect(sectionIsFolded(null, true)).toBe(true)
    expect(sectionIsFolded(null, false)).toBe(false)
    expect(sectionIsFolded(false, true)).toBe(false)
    expect(sectionIsFolded(true, false)).toBe(true)
  })

  it('starts hidden in a chat nobody touched, and after that obeys the person’s last Show or Hide', () => {
    expect(trayIsHidden(null)).toBe(true)
    expect(trayIsHidden(true)).toBe(false)
    expect(trayIsHidden(false)).toBe(true)
  })

  it('counts every kind on the hidden line, a lone question included, and nothing when nothing waits', () => {
    const none = { questions: 0, notices: 0, approvals: 0, looseEnds: 0, remarks: 0 }
    // The head leaves a lone question uncounted because "Waiting on you" comes
    // before it; the hidden line has no such words.
    expect(trayHeadCounts({ ...none, questions: 1 })).toEqual([])
    expect(trayHiddenLineCounts({ ...none, questions: 1 })).toEqual(['1 question'])
    expect(trayHiddenLineCounts({ questions: 2, notices: 1, approvals: 1, looseEnds: 3, remarks: 1 })).toEqual([
      '1 approval',
      '2 questions',
      '1 notice',
      '3 loose ends',
      '1 remark',
    ])
    // A tray drawn only to report a failed read holds nothing to count.
    expect(trayHiddenLineCounts(none)).toEqual([])
  })

  it('says on the hidden line what blocks the session first, and otherwise what blocks nothing', () => {
    const nothing = { approvalToolNames: [], questionTitles: [], noticeTitles: [], looseEndTexts: [], remarkTexts: [] }
    expect(
      trayHiddenLineWords({ ...nothing, questionTitles: ['Ship it?', 'And the docs?'], noticeTitles: ['Deploy finished'] }),
    ).toBe('Ship it?')
    expect(trayHiddenLineWords({ ...nothing, approvalToolNames: ['Bash'], questionTitles: ['Ship it?'] })).toBe(
      'Bash · Ship it?',
    )
    expect(
      trayHiddenLineWords({
        ...nothing,
        noticeTitles: ['Deploy finished'],
        looseEndTexts: ['Offered to add a test'],
        remarkTexts: ['Two chats touch this file'],
      }),
    ).toBe('Deploy finished · Offered to add a test · Two chats touch this file')
    // A parked call whose tool has no name adds no stray separator.
    expect(trayHiddenLineWords({ ...nothing, approvalToolNames: [''], questionTitles: ['Ship it?'] })).toBe('Ship it?')
    expect(trayHiddenLineWords(nothing)).toBe('')
  })
})

describe('height and what is below', () => {
  it('lets the tray take about half a tall pane', () => {
    const body = trayBodyMaximumHeightPixels({
      chatPaneHeightPixels: 800,
      roomSharedWithTranscriptPixels: 640,
      headAndFootHeightPixels: 80,
    })
    expect(body).toBe(320)
    expect(body + 80).toBeLessThanOrEqual(400)
  })

  it('leaves the transcript its room in a pane too short for half', () => {
    const body = trayBodyMaximumHeightPixels({
      chatPaneHeightPixels: 560,
      roomSharedWithTranscriptPixels: 340,
      headAndFootHeightPixels: 80,
    })
    expect(body).toBe(340 - 80 - TRANSCRIPT_ROOM_LEFT_BY_TRAY_PIXELS)
  })

  it('never goes below its least height, however short the pane', () => {
    expect(
      trayBodyMaximumHeightPixels({
        chatPaneHeightPixels: 430,
        roomSharedWithTranscriptPixels: 215,
        headAndFootHeightPixels: 88,
      }),
    ).toBe(TRAY_BODY_MINIMUM_HEIGHT_PIXELS)
  })

  it('says what is past the fold, by kind, and nothing when all is in view', () => {
    const sections = [
      { kind: 'notice' as const, topPixels: 0, bottomPixels: 40 },
      { kind: 'question' as const, topPixels: 40, bottomPixels: 200 },
      { kind: 'question' as const, topPixels: 200, bottomPixels: 380 },
      { kind: 'question' as const, topPixels: 380, bottomPixels: 520 },
    ]
    // the third question is wholly below; the second shows all but its last rows
    expect(whatIsBelowTheFold(sections, { scrollTop: 0, clientHeight: 300 })).toBe('↓ 1 more question below')
    // only the title line of the second shows, so it counts
    expect(whatIsBelowTheFold(sections, { scrollTop: 0, clientHeight: 225 })).toBe('↓ 2 more questions below')
    expect(whatIsBelowTheFold(sections, { scrollTop: 220, clientHeight: 300 })).toBeNull()
    // a few pixels past the fold is not worth a line
    expect(whatIsBelowTheFold(sections, { scrollTop: 214, clientHeight: 300 })).toBeNull()
    expect(
      whatIsBelowTheFold(
        [
          { kind: 'approval', topPixels: 300, bottomPixels: 400 },
          { kind: 'question', topPixels: 400, bottomPixels: 500 },
          { kind: 'notice', topPixels: 500, bottomPixels: 600 },
        ],
        { scrollTop: 0, clientHeight: 100 },
      ),
    ).toBe('↓ 1 more approval, 1 question, 1 notice below')
  })

  it('names loose ends and remarks below the fold', () => {
    expect(
      whatIsBelowTheFold(
        [
          { kind: 'question', topPixels: 0, bottomPixels: 80 },
          { kind: 'loose_end', topPixels: 300, bottomPixels: 400 },
          { kind: 'loose_end', topPixels: 400, bottomPixels: 500 },
          { kind: 'remark', topPixels: 500, bottomPixels: 540 },
        ],
        { scrollTop: 0, clientHeight: 100 },
      ),
    ).toBe('↓ 2 more loose ends, 1 remark below')
  })

  it('does not count a question mostly in view as one more below', () => {
    // Measured at 760px wide: five questions, the first on screen down to its last
    // choice. Counting it said "5 more questions below".
    const five = [0, 1, 2, 3, 4].map((index) => ({
      kind: 'question' as const,
      topPixels: index * 120,
      bottomPixels: index * 120 + 120,
    }))
    expect(whatIsBelowTheFold(five, { scrollTop: 0, clientHeight: 96 })).toBe('↓ 4 more questions below')
    // the last question cut at its last rows, nothing under it
    expect(whatIsBelowTheFold(five, { scrollTop: 450, clientHeight: 96 })).toBe('↓ the rest is below')
  })
})
