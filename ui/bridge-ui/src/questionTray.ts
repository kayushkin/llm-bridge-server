import {
  answerTextOf,
  SIGNAL_KIND_NOTIFICATION,
  type Signal,
  type SignalAnswerDraft,
  type SignalOption,
} from '@kayushkin/chat-core'

// The rules of the chat pane's answer tray: the one box on top of the composer
// that holds every question, notice and approval the open session is waiting on
// a person for. `components/chat/QuestionTray.tsx` draws it and calls these;
// nothing here touches the page, so `test/questionTray.test.ts` covers each.
//
// The tray replaced a stack of cards, each with its own Answer button, under a
// composer with its own Send. Two buttons sent different things, a card showed
// a label where its question should be, and one typed text was attached to a
// question by a rule nobody could see. So the tray has one button, shows every
// question's words, and says where the composer's words go.

/** How several questions are shown: every one in a stack, or one at a time
 *  behind tabs. One question has no view to choose. */
export type QuestionTrayView = 'all' | 'one_at_a_time'

export const DEFAULT_QUESTION_TRAY_VIEW: QuestionTrayView = 'all'

/** The view a stored value names. Anything else, absent included, is the
 *  default: every question shown. */
export function questionTrayViewFromStored(stored: string | null): QuestionTrayView {
  return stored === 'one_at_a_time' ? 'one_at_a_time' : DEFAULT_QUESTION_TRAY_VIEW
}

/** One question's answer while the person is still composing it.
 *
 *  `pickedOptionValues` are the values of the choices picked, in the order
 *  picked. A choice the person rewrote keeps its place here under its own
 *  value, and `editedTextByOptionValue` holds the words that go out instead,
 *  so undoing the edit puts the choice back without unpicking it. `words` is
 *  what the person typed for this question: its whole answer when it has no
 *  choices, or words to go with the picks. */
export interface TrayAnswer {
  pickedOptionValues: readonly string[]
  editedTextByOptionValue: Readonly<Record<string, string>>
  words: string
}

export const EMPTY_TRAY_ANSWER: TrayAnswer = {
  pickedOptionValues: [],
  editedTextByOptionValue: {},
  words: '',
}

/** The value a choice is known by. A producer with no separate machine value
 *  sets it to the label, so the label is the value and nothing is invented. */
export function choiceValueOf(option: SignalOption): string {
  return option.value || option.label
}

function byTimeRaised(left: Signal, right: Signal): number {
  return left.createdAt < right.createdAt ? -1 : left.createdAt > right.createdAt ? 1 : 0
}

/** The questions waiting, in the order they were asked. The server lists
 *  signals newest first; a person reads and answers them oldest first, and the
 *  numbers on the tray's sections follow that. The sort is stable, so
 *  questions raised in the same instant keep the server's order. */
export function questionsInOrderAsked(signals: readonly Signal[]): Signal[] {
  return signals.filter((signal) => signal.kind !== SIGNAL_KIND_NOTIFICATION).sort(byTimeRaised)
}

/** The notices waiting, oldest first. */
export function noticesInOrderRaised(signals: readonly Signal[]): Signal[] {
  return signals.filter((signal) => signal.kind === SIGNAL_KIND_NOTIFICATION).sort(byTimeRaised)
}

// ---------------------------------------------------------------- a click on a choice

/** Whether a click on a choice (or its number key, or Enter in its edit
 *  field) sends the answer at once.
 *
 *  Only when the click can be the whole answer: one question waiting, which
 *  takes one choice. And only while the person has not ticked "Pick first,
 *  send with the button". Several questions, or a question that takes several
 *  choices, always pick, because one click cannot answer them. */
export function clickOnChoiceSends(input: {
  questionCount: number
  questionTakesSeveralChoices: boolean
  pickFirst: boolean
}): boolean {
  return input.questionCount === 1 && !input.questionTakesSeveralChoices && !input.pickFirst
}

/** The answer after a click on a choice that only picks. A question that
 *  takes several choices toggles the one clicked; a pick-one question moves
 *  the pick to it, and a click on the picked choice takes the pick back. */
export function answerAfterChoiceClick(
  answer: TrayAnswer,
  choiceValue: string,
  questionTakesSeveralChoices: boolean,
): TrayAnswer {
  const wasPicked = answer.pickedOptionValues.includes(choiceValue)
  if (questionTakesSeveralChoices) {
    return {
      ...answer,
      pickedOptionValues: wasPicked
        ? answer.pickedOptionValues.filter((value) => value !== choiceValue)
        : [...answer.pickedOptionValues, choiceValue],
    }
  }
  return { ...answer, pickedOptionValues: wasPicked ? [] : [choiceValue] }
}

/** The answer after Enter in a choice's edit field: the choice is picked, by
 *  the same rule as a click that picks, and goes out as the edited words.
 *  Words that are empty or the choice's own label are no edit at all, so the
 *  row is simply picked as it stands. Unlike a click, Enter never unpicks. */
export function answerAfterChoiceEdit(
  answer: TrayAnswer,
  option: SignalOption,
  editedWords: string,
  questionTakesSeveralChoices: boolean,
): TrayAnswer {
  const choiceValue = choiceValueOf(option)
  const words = editedWords.trim()
  const editedTextByOptionValue = { ...answer.editedTextByOptionValue }
  if (words === '' || words === option.label) delete editedTextByOptionValue[choiceValue]
  else editedTextByOptionValue[choiceValue] = words
  const alreadyPicked = answer.pickedOptionValues.includes(choiceValue)
  const pickedOptionValues = questionTakesSeveralChoices
    ? alreadyPicked
      ? answer.pickedOptionValues
      : [...answer.pickedOptionValues, choiceValue]
    : [choiceValue]
  return { ...answer, pickedOptionValues, editedTextByOptionValue }
}

/** The answer after "undo" on an edited choice: its own words again, still
 *  picked or not as it was. */
export function answerAfterEditUndone(answer: TrayAnswer, choiceValue: string): TrayAnswer {
  const editedTextByOptionValue = { ...answer.editedTextByOptionValue }
  delete editedTextByOptionValue[choiceValue]
  return { ...answer, editedTextByOptionValue }
}

/** The words each picked choice goes out as, in the order the question lists
 *  its choices, so "Lint" ticked before "Unit tests" still reads as the
 *  question read. */
export function pickedChoicesAsSent(question: Signal, answer: TrayAnswer): string[] {
  return question.options
    .map(choiceValueOf)
    .filter((value) => answer.pickedOptionValues.includes(value))
    .map((value) => answer.editedTextByOptionValue[value] ?? value)
}

/** One question's answer in the shape the answer verb takes. */
export function answerDraftOf(question: Signal, answer: TrayAnswer | undefined): SignalAnswerDraft {
  const composed = answer ?? EMPTY_TRAY_ANSWER
  return { pickedOptionValues: pickedChoicesAsSent(question, composed), text: composed.words }
}

/** Whether a question has anything to send: a picked choice or typed words. */
export function questionIsAnswered(question: Signal, answer: TrayAnswer | undefined): boolean {
  return answerTextOf(answerDraftOf(question, answer)) !== ''
}

// ---------------------------------------------------------------- where the composer's words go

/** What the composer under the tray is the text box for.
 *
 *  - `message`: no question is on screen (none waiting, or the tray is
 *    hidden), so the composer sends an ordinary message.
 *  - `question`: the words belong to one question. `isItsOnlyAnswer` is set
 *    when that question has no choices, so the composer is the only way to
 *    answer it and the tray says so on the question.
 *  - `note`: a note for the whole reply. */
export type ComposerTarget =
  | { kind: 'message' }
  | { kind: 'question'; questionId: string; isItsOnlyAnswer: boolean }
  | { kind: 'note' }

/** Which of those the composer is, from what the tray shows.
 *
 *  One at a time, and with one question, the composer belongs to the question
 *  on screen. With several shown at once it belongs to the one question that
 *  has no choices, when there is exactly one, because nothing in the tray can
 *  answer that question. With two or more such questions each gets a box of
 *  its own (`questionsWithOwnBox`), and with none every question has choices;
 *  in both cases the composer is a note for the whole reply. */
export function composerTargetFor(input: {
  questions: readonly Signal[]
  view: QuestionTrayView
  currentQuestionId: string | null
  trayIsOpen: boolean
}): ComposerTarget {
  const { questions, view, currentQuestionId, trayIsOpen } = input
  if (!trayIsOpen || questions.length === 0) return { kind: 'message' }
  const onlyQuestionOnScreen =
    questions.length === 1
      ? questions[0]
      : view === 'one_at_a_time'
        ? (questions.find((question) => question.id === currentQuestionId) ?? questions[0])
        : undefined
  if (onlyQuestionOnScreen) {
    return {
      kind: 'question',
      questionId: onlyQuestionOnScreen.id,
      isItsOnlyAnswer: onlyQuestionOnScreen.options.length === 0,
    }
  }
  const withoutChoices = questions.filter((question) => question.options.length === 0)
  if (withoutChoices.length === 1) {
    return { kind: 'question', questionId: (withoutChoices[0] as Signal).id, isItsOnlyAnswer: true }
  }
  return { kind: 'note' }
}

/** A string that changes exactly when the composer's target does. */
export function composerTargetKey(target: ComposerTarget): string {
  return target.kind === 'question' ? `question:${target.questionId}` : target.kind
}

/** The questions that draw a text box of their own in the tray: every
 *  question with no choices, when all are shown and two or more have none.
 *  A question with choices never gets a second box; its words go on the
 *  choice the person edits. */
export function questionsWithOwnBox(questions: readonly Signal[], view: QuestionTrayView): string[] {
  if (questions.length < 2 || view !== 'all') return []
  const withoutChoices = questions.filter((question) => question.options.length === 0)
  return withoutChoices.length >= 2 ? withoutChoices.map((question) => question.id) : []
}

/** What the empty composer says it is for. */
export function composerPlaceholderFor(target: ComposerTarget, questions: readonly Signal[], view: QuestionTrayView): string | null {
  if (target.kind === 'message') return null
  if (target.kind === 'note') return 'Add a note for the whole reply (optional)…'
  const several = questions.length > 1
  if (several && view === 'one_at_a_time') {
    return target.isItsOnlyAnswer ? 'Type your answer to this question…' : 'Add words for this question (optional)…'
  }
  if (!target.isItsOnlyAnswer) return 'Type words to send with your pick, or your own answer…'
  if (!several) return 'Type your answer…'
  const index = questions.findIndex((question) => question.id === target.questionId)
  const title = (questions[index] as Signal).title
  return `Answer to ${index + 1}: ${title.charAt(0).toLowerCase()}${title.slice(1)}…`
}

/** The words the tray holds that are not in the composer right now: each
 *  question's (inside its `TrayAnswer`) and the note for the whole reply. */
export interface TrayWords {
  answersByQuestionId: Readonly<Record<string, TrayAnswer>>
  note: string
}

function joinedWords(...parts: string[]): string {
  return parts.map((part) => part.trim()).filter((part) => part !== '').join('\n\n')
}

function wordsHeldFor(target: ComposerTarget, words: TrayWords): string {
  if (target.kind === 'note') return words.note
  if (target.kind === 'question') return words.answersByQuestionId[target.questionId]?.words ?? ''
  return ''
}

function withWordsHeldFor(target: ComposerTarget, words: TrayWords, text: string): TrayWords {
  if (target.kind === 'note') return { ...words, note: text }
  if (target.kind === 'question') {
    const answer = words.answersByQuestionId[target.questionId] ?? EMPTY_TRAY_ANSWER
    return {
      ...words,
      answersByQuestionId: { ...words.answersByQuestionId, [target.questionId]: { ...answer, words: text } },
    }
  }
  return words
}

/** What happens to the typed words when the composer changes what it is for:
 *  a tab is chosen, the view is switched, a question is answered or skipped,
 *  the tray is hidden or shown.
 *
 *  The words in the composer stay with what they were typed for: they are put
 *  away under the old target and the new target's words come up into the
 *  composer, so each tab keeps its answer.
 *
 *  Hiding the tray is the exception. The composer becomes an ordinary message
 *  box and KEEPS its text, because pressing Esc to send the words as a plain
 *  message must not empty the box. Showing the tray again leaves that text in
 *  the composer and adds whatever was put away for the new target before it. */
export function wordsAfterComposerRetargets(input: {
  words: TrayWords
  from: ComposerTarget
  to: ComposerTarget
  composerText: string
}): { words: TrayWords; composerText: string } {
  const { words, from, to, composerText } = input
  if (composerTargetKey(from) === composerTargetKey(to)) return { words, composerText }
  if (to.kind === 'message') return { words, composerText }
  if (from.kind === 'message') {
    return {
      words: withWordsHeldFor(to, words, ''),
      composerText: joinedWords(wordsHeldFor(to, words), composerText),
    }
  }
  const putAway = withWordsHeldFor(from, words, joinedWords(wordsHeldFor(from, words), composerText))
  return { words: withWordsHeldFor(to, putAway, ''), composerText: wordsHeldFor(to, putAway) }
}

/** Every question's answer as it goes out, with the composer's words where
 *  they belong.
 *
 *  Words for a question join that question's answer, after anything already
 *  typed for it. A note for the whole reply joins the LAST question's answer:
 *  the wire carries one text per question and no note, and the answers reach
 *  the session as one message in the order asked, so the note is the last
 *  thing in it. */
export function answersToSend(input: {
  questions: readonly Signal[]
  words: TrayWords
  target: ComposerTarget
  composerText: string
}): Record<string, SignalAnswerDraft> {
  const { questions, words, target, composerText } = input
  const note = joinedWords(words.note, target.kind === 'note' ? composerText : '')
  const lastQuestion = questions[questions.length - 1]
  const drafts: Record<string, SignalAnswerDraft> = {}
  for (const question of questions) {
    const draft = answerDraftOf(question, words.answersByQuestionId[question.id])
    const forThisQuestion = target.kind === 'question' && target.questionId === question.id ? composerText : ''
    const noteHere = question === lastQuestion ? note : ''
    drafts[question.id] = { ...draft, text: joinedWords(draft.text ?? '', forThisQuestion, noteHere) }
  }
  return drafts
}

// ---------------------------------------------------------------- the one button

/** The composer's button while the tray is open on a question. */
export interface TrayButton {
  label: string
  /** `next` moves to the next tab and sends nothing; `answer` sends. */
  action: 'answer' | 'next'
  enabled: boolean
}

/** What the button says and whether it can be pressed.
 *
 *  One question: "Answer". Several: "Answer all N", which waits until every
 *  question has an answer, because the reply goes out once. One at a time,
 *  the button is "Next →" until the last tab, where it becomes the send. Next
 *  waits for the current question's answer; the tabs still let a person jump
 *  past a question and come back. */
export function trayButtonFor(input: {
  questions: readonly Signal[]
  view: QuestionTrayView
  currentQuestionId: string | null
  drafts: Readonly<Record<string, SignalAnswerDraft>>
}): TrayButton {
  const { questions, view, currentQuestionId, drafts } = input
  const answered = (question: Signal): boolean => answerTextOf(drafts[question.id]) !== ''
  const everyOneAnswered = questions.every(answered)
  if (questions.length === 1) return { label: 'Answer', action: 'answer', enabled: everyOneAnswered }
  const send: TrayButton = { label: `Answer all ${questions.length}`, action: 'answer', enabled: everyOneAnswered }
  if (view !== 'one_at_a_time') return send
  const currentIndex = Math.max(0, questions.findIndex((question) => question.id === currentQuestionId))
  if (currentIndex === questions.length - 1) return send
  return { label: 'Next →', action: 'next', enabled: answered(questions[currentIndex] as Signal) }
}

/** The tab "Next →" moves to: the first question after the current one that
 *  has no answer yet, else simply the next tab. */
export function questionAfter(
  questions: readonly Signal[],
  currentQuestionId: string | null,
  drafts: Readonly<Record<string, SignalAnswerDraft>>,
): string | null {
  const currentIndex = Math.max(0, questions.findIndex((question) => question.id === currentQuestionId))
  const later = questions.slice(currentIndex + 1)
  const next = later.find((question) => answerTextOf(drafts[question.id]) === '') ?? later[0]
  return next?.id ?? null
}

/** The question the number keys pick choices of: the only question on
 *  screen, when it has choices. With several shown at once a bare "2" could
 *  mean any of them, so the keys do nothing. */
export function questionTakingNumberKeys(
  questions: readonly Signal[],
  view: QuestionTrayView,
  currentQuestionId: string | null,
): Signal | null {
  const onScreen =
    questions.length === 1
      ? questions[0]
      : view === 'one_at_a_time'
        ? (questions.find((question) => question.id === currentQuestionId) ?? questions[0])
        : undefined
  return onScreen && onScreen.options.length > 0 ? onScreen : null
}

// ---------------------------------------------------------------- skipping

/** The questions that close together with one: the ones asked with it, in one
 *  tool call or one turn. The server dismisses a tool call's questions as one
 *  refusal, so a person cannot skip half of them. */
export function questionsSkippedWith(questions: readonly Signal[], questionId: string): string[] {
  const skipped = questions.find((question) => question.id === questionId)
  if (!skipped) return []
  if (skipped.requestId === '') return [skipped.id]
  return questions.filter((question) => question.requestId === skipped.requestId).map((question) => question.id)
}

/** What the Skip in the tray's head closes, and what it is called.
 *
 *  One at a time, it skips the question on screen with the ones asked with
 *  it. With every question shown it skips them all, and says so; each section
 *  then has a skip of its own when the questions were not all asked together
 *  (`sectionsHaveOwnSkip`). */
export function skipFromHead(
  questions: readonly Signal[],
  view: QuestionTrayView,
  currentQuestionId: string | null,
): { questionIds: string[]; label: string } {
  const everyId = questions.map((question) => question.id)
  const current = questions.find((question) => question.id === currentQuestionId) ?? questions[0]
  const questionIds =
    view === 'one_at_a_time' && current ? questionsSkippedWith(questions, current.id) : everyId
  if (questionIds.length === everyId.length) {
    return { questionIds, label: everyId.length === 1 ? 'Skip' : `Skip all ${everyId.length}` }
  }
  return { questionIds, label: questionIds.length === 1 ? 'Skip this one' : `Skip these ${questionIds.length}` }
}

/** Whether each question section draws its own skip: every question is on
 *  screen and they were not all asked together, so one can go and the rest
 *  stay. */
export function sectionsHaveOwnSkip(questions: readonly Signal[], view: QuestionTrayView): boolean {
  const first = questions[0]
  if (!first || questions.length < 2 || view !== 'all') return false
  return questionsSkippedWith(questions, first.id).length < questions.length
}

// ---------------------------------------------------------------- the head line, notices, hiding

function counted(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`
}

/** How many of each kind the tray holds. Loose ends are what the chat's brief
 *  found it left unanswered, and remarks are the orchestrator's on it: the same
 *  items the chat's card on the signals page shows. */
export interface TrayCounts {
  questions: number
  notices: number
  approvals: number
  looseEnds: number
  remarks: number
}

/** Each kind's count in words, in the order the tray names them: what blocks the
 *  session first. */
function countsInWords(counts: TrayCounts): string[] {
  const parts: string[] = []
  if (counts.approvals > 0) parts.push(counted(counts.approvals, 'approval', 'approvals'))
  if (counts.questions > 0) parts.push(counted(counts.questions, 'question', 'questions'))
  if (counts.notices > 0) parts.push(counted(counts.notices, 'notice', 'notices'))
  if (counts.looseEnds > 0) parts.push(counted(counts.looseEnds, 'loose end', 'loose ends'))
  if (counts.remarks > 0) parts.push(counted(counts.remarks, 'remark', 'remarks'))
  return parts
}

/** The parts of the tray's head line after "Waiting on you". One lone
 *  question needs no count; anything more is counted by kind. */
export function trayHeadCounts(counts: TrayCounts): string[] {
  const onlyOneQuestion =
    counts.questions === 1 && counts.notices === 0 && counts.approvals === 0 && counts.looseEnds === 0 && counts.remarks === 0
  return onlyOneQuestion ? [] : countsInWords(counts)
}

/** Whether a section that blocks nothing — the notices, the loose ends, the
 *  remarks — is folded to its one line. A person's own click decides once they
 *  have clicked, and is kept for that chat (`questionTrayChoicesBySession.ts`).
 *  Until then it starts folded when a question or an approval is waiting, so
 *  that gets the room, and open when nothing blocks the session. */
export function sectionIsFolded(personFolded: boolean | null, questionOrApprovalWaiting: boolean): boolean {
  return personFolded ?? questionOrApprovalWaiting
}

/** Whether the tray is folded to its one line. It starts that way in every
 *  chat, so opening a chat shows its transcript and not a box of questions,
 *  and it stays that way until the person presses Show. After that their own
 *  last Show or Hide in that chat decides (`questionTrayChoicesBySession.ts`
 *  keeps it). Nothing that arrives opens it: a new question, notice or
 *  approval is counted on the hidden line, which is what says something
 *  waits. */
export function trayIsHidden(shownByPerson: boolean | null): boolean {
  return shownByPerson !== true
}

/** Each kind's count on the hidden line. Unlike the head, the line has no
 *  "Waiting on you" before it, so a lone question is counted too: the count
 *  is the only thing there that says what waits. Nothing waiting is no
 *  counts, never a made-up one. */
export function trayHiddenLineCounts(counts: TrayCounts): string[] {
  return countsInWords(counts)
}

/** The words after the counts on the hidden line: what blocks the session
 *  first. A parked tool call is named by its tool, then comes the first
 *  question as asked. With neither, the line carries the words of what blocks
 *  nothing, in the order the tray lists them. */
export function trayHiddenLineWords(waiting: {
  approvalToolNames: readonly string[]
  questionTitles: readonly string[]
  noticeTitles: readonly string[]
  looseEndTexts: readonly string[]
  remarkTexts: readonly string[]
}): string {
  const blocking = [...waiting.approvalToolNames, ...waiting.questionTitles.slice(0, 1)]
  const shown =
    blocking.length > 0 ? blocking : [...waiting.noticeTitles, ...waiting.looseEndTexts, ...waiting.remarkTexts]
  return shown.filter((words) => words !== '').join(' · ')
}

// ---------------------------------------------------------------- height and what is below

/** The least room the tray's body takes before it scrolls, so a question's
 *  words and its first choice always show. */
export const TRAY_BODY_MINIMUM_HEIGHT_PIXELS = 96

/** The room the tray leaves the transcript when the pane is short, so a few
 *  lines of what the question is about stay in view above it. */
export const TRANSCRIPT_ROOM_LEFT_BY_TRAY_PIXELS = 120

/** How tall the tray's scrolling body may grow. Two limits, and the smaller
 *  one wins: about half the chat pane, and whatever leaves the transcript
 *  `TRANSCRIPT_ROOM_LEFT_BY_TRAY_PIXELS` of the room the two share. Past that
 *  the body scrolls inside, so a long stack of questions never takes the
 *  transcript away. Only in a pane too short for both does the transcript
 *  give way, down to the tray's least body height.
 *
 *  `roomSharedWithTranscriptPixels` is the height of the tray and the
 *  transcript together: what is left of the pane under its header and above
 *  the composer. */
export function trayBodyMaximumHeightPixels({
  chatPaneHeightPixels,
  roomSharedWithTranscriptPixels,
  headAndFootHeightPixels,
}: {
  chatPaneHeightPixels: number
  roomSharedWithTranscriptPixels: number
  headAndFootHeightPixels: number
}): number {
  const aboutHalfThePane = Math.round(chatPaneHeightPixels * 0.5) - headAndFootHeightPixels
  const leavingTheTranscriptItsRoom =
    roomSharedWithTranscriptPixels - headAndFootHeightPixels - TRANSCRIPT_ROOM_LEFT_BY_TRAY_PIXELS
  return Math.max(TRAY_BODY_MINIMUM_HEIGHT_PIXELS, Math.min(aboutHalfThePane, leavingTheTranscriptItsRoom))
}

/** One section of the tray's body, measured from the top of what scrolls. */
export interface TraySectionExtent {
  kind: 'question' | 'notice' | 'approval' | 'loose_end' | 'remark'
  topPixels: number
  bottomPixels: number
}

/** How much of a section may show above the fold and still count as one more
 *  below it: about its title line. */
export const SECTION_SHOWING_ONLY_ITS_TITLE_PIXELS = 32

/** The line at the foot of a scrolled tray that says what is below, or null
 *  when everything is in view.
 *
 *  A section counts as one more below while no more than its title line shows
 *  above the fold, so a question cut just under its title is named, not
 *  hidden. A section mostly in view whose last rows are cut is not "one more":
 *  counting it said "5 more questions below" with the first of the five on
 *  screen. When only such a cut section runs past the fold, the line says the
 *  rest is below. A few pixels past the fold is not worth a line. */
export function whatIsBelowTheFold(
  sections: readonly TraySectionExtent[],
  scroll: { scrollTop: number; clientHeight: number },
): string | null {
  const fold = scroll.scrollTop + scroll.clientHeight
  const pastTheFold = sections.filter((section) => section.bottomPixels > fold + 8)
  if (pastTheFold.length === 0) return null
  const below = pastTheFold.filter((section) => section.topPixels > fold - SECTION_SHOWING_ONLY_ITS_TITLE_PIXELS)
  if (below.length === 0) return '↓ the rest is below'
  const count = (kind: TraySectionExtent['kind']): number => below.filter((section) => section.kind === kind).length
  const parts = countsInWords({
    approvals: count('approval'),
    questions: count('question'),
    notices: count('notice'),
    looseEnds: count('loose_end'),
    remarks: count('remark'),
  })
  const [first, ...rest] = parts as [string, ...string[]]
  const firstWithMore = first.replace(/^(\d+) /, '$1 more ')
  return `↓ ${[firstWithMore, ...rest].join(', ')} below`
}
