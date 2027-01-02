import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type JSX,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import {
  acknowledgeSignal,
  answerQuestionsInOneReply,
  answerTextOf,
  dismissSignal,
  HOOK_SOURCE_USER_INPUT,
  openLooseEnds,
  SIGNAL_SEVERITY_WARN,
  useChatContext,
  useComposer,
  useOpenSignals,
  usePendingPermissions,
  useSessionBriefs,
  type HookResolveInput,
  type PendingHook,
  type Signal,
  type SignalOption,
} from '@kayushkin/chat-core'
import { closeAllHoverLabel, closeProgressWords, stepsClosingChat, trayOffersCloseAll } from '../../closeOpenItems'
import { tooltip } from '../../tooltip'
import { LooseEndRow, RemarkRow, useOrchestratorRemarks } from './ChatBriefCards'
import { useCloseInOrder } from './useCloseInOrder'
import {
  answerAfterChoiceClick,
  answerAfterChoiceEdit,
  answerAfterEditUndone,
  answersToSend,
  choiceValueOf,
  clickOnChoiceSends,
  composerPlaceholderFor,
  composerTargetFor,
  composerTargetKey,
  EMPTY_TRAY_ANSWER,
  noticesInOrderRaised,
  pickedChoicesAsSent,
  questionAfter,
  questionsInOrderAsked,
  questionsSkippedWith,
  questionsWithOwnBox,
  questionTakingNumberKeys,
  sectionIsFolded,
  sectionsHaveOwnSkip,
  skipFromHead,
  trayBodyMaximumHeightPixels,
  trayButtonFor,
  trayHeadCounts,
  trayHiddenLineCounts,
  trayHiddenLineWords,
  trayIsHidden,
  whatIsBelowTheFold,
  wordsAfterComposerRetargets,
  type ComposerTarget,
  type QuestionTrayView,
  type TrayAnswer,
  type TraySectionExtent,
  type TrayWords,
} from '../../questionTray'
import type { QuestionTrayChoices } from '../../questionTrayChoicesBySession'
import { chatHasOpenItems, expectedTrayRoom } from '../../trayRoom'
import { useShownOnceKnown } from '../../useShownOnceKnown'
import {
  loadPickFirst,
  loadQuestionTrayChoicesOfSession,
  loadQuestionTrayView,
  loadTrayHeightOfSession,
  savePickFirst,
  saveQuestionTrayChoiceOfSession,
  saveQuestionTrayView,
  saveTrayHeightOfSession,
} from './questionTrayPreferences'
import { SignalBodyMarkdown, SignalInlineMarkdown } from './signalMarkdown'

type ResolveFn = (input: HookResolveInput) => Promise<void>

/** What the composer under the tray does while a question is on screen: its
 *  one button sends the picks and the typed words together, and its empty box
 *  says what the words are for. Null means the composer is an ordinary message
 *  box (nothing waiting, only notices or approvals, or the tray is hidden). */
export interface ComposerAnswering {
  placeholder: string
  buttonLabel: string
  /** `next` moves to the next question's tab and sends nothing. */
  action: 'answer' | 'next'
  /** False until there is something to send (or, for Next, an answer to the
   *  question on screen). */
  canSubmit: boolean
  busy: boolean
  /** Sends every answer with `composerText` where it belongs, or moves to the
   *  next tab. Resolves true when the answers went out. */
  submit: (composerText: string) => Promise<boolean>
  /** Folds the tray to its one line, which gives the composer back. */
  hide: () => void
}

/** The answer tray: everything the open session is waiting on a person for,
 *  in one box on top of the composer. It holds the same items as the chat's
 *  card on the signals page, and the approvals besides.
 *
 *  Five things reach it:
 *
 *   - **Questions** (open signals of kind question). Each shows its words and
 *     its choices. The composer below is the text box and its one button sends
 *     picks and words together, through `answerQuestionsInOneReply`.
 *   - **Notices** (open signals of kind notification), folded to one line with
 *     a tick each and Clear all.
 *   - **Loose ends** the chat's brief found it left unanswered, from
 *     `useSessionBriefs` for this chat alone, each with the card's own answer
 *     box, Answer and Dismiss (`LooseEndRow`), folded like the notices.
 *   - **The orchestrator's remarks** on the chat, each with Close
 *     (`RemarkRow`), folded like the notices.
 *   - **Parked tool calls with no signal behind them**: a permission gate,
 *     answered allow or deny, once. There is no record to answer and nothing
 *     to say beyond yes or no, so it keeps its own card.
 *
 *  Close all in the head closes the first four, in the order and with the stop
 *  `closeOpenItems.ts` sets; it leaves the approvals, which only allow or deny
 *  answers.
 *
 *  **It starts hidden, folded to one line that counts what waits, in every
 *  chat**, so opening a chat shows its transcript and not a box of questions.
 *  Show opens it, and that Show or a later Hide, and each section's fold, are
 *  remembered for that chat in this browser (`questionTrayPreferences.ts`), so
 *  moving to another chat and back finds the tray as it was left. Nothing that
 *  arrives opens a hidden tray; the line counts it. While hidden the composer
 *  is an ordinary message box: a message sent there answers a question the
 *  session derived from its last reply, as the server closes such a question
 *  with any message, and leaves a parked tool call waiting on the line.
 *
 *  A parked request is "covered" when a signal row was minted from it, because
 *  the tray already draws that row as a question. When the signals read FAILS
 *  nothing is covered, and every parked request, questions included, falls
 *  through to an approval card. That is the right way round: the raw card says
 *  less, but the session stays answerable. Hiding a parked call because a
 *  separate read failed would freeze it with nothing on screen to say why.
 *
 *  The rules — what a click does, where the composer's words go, what is sent,
 *  how tall the tray grows — are in `src/questionTray.ts`, tested there. This
 *  component holds the answers being composed and draws.
 *
 *  Takes a session id, NOT `string | null`, and the caller guards and keys it
 *  by session. `useOpenSignals` reads across EVERY session when given no id,
 *  so a null threaded through here would fill the chat pane with other
 *  sessions' questions the moment no session was selected.
 *
 *  Deliberately WITHOUT "always allow / always deny" on an approval: those
 *  write a standing rule into permission-store, and a one-shot decision is
 *  the whole of what a parked call needs.
 *
 *  Renders nothing when there is nothing waiting. */
export default function QuestionTray({
  sessionId,
  onComposerAnswering,
}: {
  sessionId: string
  onComposerAnswering: (answering: ComposerAnswering | null) => void
}): JSX.Element | null {
  const { api } = useChatContext()
  const { signals, loading: signalsLoading, error: readError } = useOpenSignals(sessionId)
  const { pending, resolve } = usePendingPermissions(sessionId)
  const { draft, setDraft } = useComposer(sessionId)
  const sessionBriefs = useSessionBriefs({ sessionId })
  const orchestratorRemarks = useOrchestratorRemarks({ sessionId, closedFrom: "in the chat's answer tray" })
  const closer = useCloseInOrder("in the chat's answer tray")

  const questions = useMemo(() => questionsInOrderAsked(signals), [signals])
  const notices = useMemo(() => noticesInOrderRaised(signals), [signals])
  const looseEnds = useMemo(
    () => sessionBriefs.briefs.filter((brief) => brief.sessionId === sessionId).flatMap((brief) => openLooseEnds(brief)),
    [sessionBriefs.briefs, sessionId],
  )
  const remarks = useMemo(
    () => orchestratorRemarks.remarks.filter((remark) => remark.session_id === sessionId),
    [orchestratorRemarks.remarks, sessionId],
  )
  const closeAllSteps = useMemo(() => stepsClosingChat({ signals, looseEnds, remarks }), [signals, looseEnds, remarks])
  const approvals = useMemo(() => {
    const covered = new Set(signals.map((signal) => signal.requestId).filter((id) => id !== ''))
    return pending.filter((hook) => !covered.has(hook.requestId))
  }, [signals, pending])

  const [answersByQuestionId, setAnswersByQuestionId] = useState<Readonly<Record<string, TrayAnswer>>>({})
  const [note, setNote] = useState('')
  const [view, setView] = useState<QuestionTrayView>(loadQuestionTrayView)
  const [pickFirst, setPickFirst] = useState<boolean>(loadPickFirst)
  const [chosenQuestionId, setChosenQuestionId] = useState<string | null>(null)
  const [editing, setEditing] = useState<{ questionId: string; choiceValue: string; text: string } | null>(null)
  // What the person did with this chat's tray: read once when the tray mounts,
  // which is once per chat, and saved with every click.
  const [choicesByPerson, setChoicesByPerson] = useState<QuestionTrayChoices>(() =>
    loadQuestionTrayChoicesOfSession(sessionId),
  )
  const chooseForThisChat = useCallback(
    (change: QuestionTrayChoices): void => {
      setChoicesByPerson((before) => ({ ...before, ...change }))
      saveQuestionTrayChoiceOfSession(sessionId, change)
    },
    [sessionId],
  )
  // Drawn once, whole: its reads answer one after another, and each answer would move the
  // transcript. Until then its room is held, when it is known to have one.
  const everyReadAnswered = !signalsLoading && !sessionBriefs.loading && !orchestratorRemarks.loading
  const ready = useShownOnceKnown(everyReadAnswered, sessionId)
  const [rememberedHeight] = useState(() => loadTrayHeightOfSession(sessionId))
  const [sending, setSending] = useState(false)
  // A Close all run holds the tray's buttons as a send does, so an answer cannot
  // go out to a question the run is about to dismiss.
  const busy = sending || closer.progress !== null
  const [sendError, setSendError] = useState<string | null>(null)

  const currentQuestionId =
    questions.find((question) => question.id === chosenQuestionId)?.id ?? questions[0]?.id ?? null
  const several = questions.length > 1
  const oneAtATime = several && view === 'one_at_a_time'
  const questionsOnScreen = oneAtATime
    ? questions.filter((question) => question.id === currentQuestionId)
    : questions

  const hidden = trayIsHidden(choicesByPerson.trayShown ?? null)
  const nothingWaiting =
    questions.length === 0 &&
    notices.length === 0 &&
    approvals.length === 0 &&
    looseEnds.length === 0 &&
    remarks.length === 0

  const target = useMemo(
    () => composerTargetFor({ questions, view, currentQuestionId, trayIsOpen: !hidden }),
    [questions, view, currentQuestionId, hidden],
  )
  const words: TrayWords = useMemo(() => ({ answersByQuestionId, note }), [answersByQuestionId, note])
  const drafts = answersToSend({ questions, words, target, composerText: draft })
  const button = trayButtonFor({ questions, view, currentQuestionId, drafts })

  // The typed words follow what they were typed for. When the composer changes
  // what it is the box for — a tab, the view switch, a question answered
  // elsewhere, hide and show — the words in it are put away under the old
  // target and the new target's come up (`wordsAfterComposerRetargets`).
  const latest = useRef({ words, draft })
  latest.current = { words, draft }
  const previousTarget = useRef<ComposerTarget>({ kind: 'message' })
  const targetKey = composerTargetKey(target)
  useEffect(() => {
    const from = previousTarget.current
    previousTarget.current = target
    const moved = wordsAfterComposerRetargets({
      words: latest.current.words,
      from,
      to: target,
      composerText: latest.current.draft,
    })
    if (moved.words !== latest.current.words) {
      setAnswersByQuestionId(moved.words.answersByQuestionId)
      setNote(moved.words.note)
    }
    if (moved.composerText !== latest.current.draft) setDraft(moved.composerText)
    // Keyed on the target's key alone: the words and the draft are read at the
    // moment the target changes, not followed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [targetKey])

  const sendAnswers = useCallback(
    async (composerText: string, wordsToSend: TrayWords): Promise<boolean> => {
      setSending(true)
      setSendError(null)
      try {
        await answerQuestionsInOneReply(
          api,
          questions,
          answersToSend({ questions, words: wordsToSend, target, composerText }),
        )
        setAnswersByQuestionId({})
        setNote('')
        setEditing(null)
        setDraft('')
        return true
      } catch (error) {
        // Nothing is cleared: the picks and the words stay for another try.
        setSendError(error instanceof Error ? error.message : String(error))
        return false
      } finally {
        setSending(false)
      }
    },
    [api, questions, target, setDraft],
  )

  const hide = useCallback(() => {
    setEditing(null)
    chooseForThisChat({ trayShown: false })
  }, [chooseForThisChat])

  const submitFromComposer = useCallback(
    async (composerText: string): Promise<boolean> => {
      if (button.action === 'next') {
        setChosenQuestionId(questionAfter(questions, currentQuestionId, drafts))
        return false
      }
      return sendAnswers(composerText, words)
    },
    [button.action, questions, currentQuestionId, drafts, sendAnswers, words],
  )

  // The composer is a sibling, not a child, so what it should do is handed up
  // to the pane. `submit` and `hide` go through refs: the object the composer
  // holds then changes only when what it DRAWS changes, never per keystroke.
  const submitRef = useRef(submitFromComposer)
  submitRef.current = submitFromComposer
  const hideRef = useRef(hide)
  hideRef.current = hide
  const answeringShown = ready && !hidden && questions.length > 0
  const placeholder = composerPlaceholderFor(target, questions, view)
  const answering = useMemo<ComposerAnswering | null>(
    () =>
      answeringShown && placeholder !== null
        ? {
            placeholder,
            buttonLabel: button.label,
            action: button.action,
            canSubmit: button.enabled,
            busy,
            submit: (composerText) => submitRef.current(composerText),
            hide: () => hideRef.current(),
          }
        : null,
    [answeringShown, placeholder, button.label, button.action, button.enabled, busy],
  )
  useEffect(() => {
    onComposerAnswering(answering)
  }, [answering, onComposerAnswering])
  useEffect(() => () => onComposerAnswering(null), [onComposerAnswering])

  // ---- what a click, a number key and an edit do

  const answerOf = (question: Signal): TrayAnswer => answersByQuestionId[question.id] ?? EMPTY_TRAY_ANSWER
  const sendsOnClick = (question: Signal): boolean =>
    clickOnChoiceSends({
      questionCount: questions.length,
      questionTakesSeveralChoices: question.allowMultipleOptions,
      pickFirst,
    })

  const applyAnswer = (question: Signal, answer: TrayAnswer, send: boolean): void => {
    const nextAnswers = { ...answersByQuestionId, [question.id]: answer }
    setAnswersByQuestionId(nextAnswers)
    if (send) void sendAnswers(draft, { answersByQuestionId: nextAnswers, note })
  }

  const chooseOption = (question: Signal, option: SignalOption): void => {
    if (busy) return
    const choiceValue = choiceValueOf(option)
    if (sendsOnClick(question)) {
      applyAnswer(question, { ...answerOf(question), pickedOptionValues: [choiceValue] }, true)
      return
    }
    applyAnswer(question, answerAfterChoiceClick(answerOf(question), choiceValue, question.allowMultipleOptions), false)
  }

  const commitEdit = (question: Signal, option: SignalOption): void => {
    if (!editing || busy) return
    const edited = answerAfterChoiceEdit(answerOf(question), option, editing.text, question.allowMultipleOptions)
    setEditing(null)
    applyAnswer(question, edited, sendsOnClick(question))
  }

  const skip = async (questionIds: readonly string[]): Promise<void> => {
    setSending(true)
    setSendError(null)
    try {
      for (const id of questionIds) await dismissSignal(api, id)
    } catch (error) {
      setSendError(error instanceof Error ? error.message : String(error))
    } finally {
      setSending(false)
    }
  }

  const clearNotices = async (noticeIds: readonly string[]): Promise<void> => {
    setSending(true)
    setSendError(null)
    try {
      for (const id of noticeIds) await acknowledgeSignal(api, id)
    } catch (error) {
      setSendError(error instanceof Error ? error.message : String(error))
    } finally {
      setSending(false)
    }
  }

  const numberKeyQuestion = questionTakingNumberKeys(questions, view, currentQuestionId)
  const onTrayKeyDown = (event: KeyboardEvent<HTMLElement>): void => {
    if (event.altKey || event.ctrlKey || event.metaKey) return
    const typing = /^(INPUT|TEXTAREA|SELECT)$/.test((event.target as HTMLElement).tagName)
    if (event.key === 'Escape' && !typing && !hidden) {
      event.preventDefault()
      event.stopPropagation()
      hide()
      return
    }
    // Number keys pick only while the focus is inside the tray, because the
    // same keys switch the chat's panes everywhere else, and never while typing.
    const digit = /^Digit([1-9])$/.exec(event.code)
    if (!digit || typing || hidden || event.shiftKey || event.repeat || !numberKeyQuestion) return
    const option = numberKeyQuestion.options[Number(digit[1]) - 1]
    if (!option) return
    event.preventDefault()
    event.stopPropagation()
    chooseOption(numberKeyQuestion, option)
  }

  // ---- height: about half the chat pane, then the body scrolls and says what is below

  const trayRef = useRef<HTMLElement>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const [paneRoom, setPaneRoom] = useState<{ chatPane: number; sharedWithTranscript: number; headAndFoot: number } | null>(
    null,
  )
  const [belowTheFold, setBelowTheFold] = useState<string | null>(null)
  // Drawn for a failed signals read too, since that read failing can hide a
  // question that blocks the session. A failed briefs or remarks read hides only
  // items that block nothing, so it shows inside a tray drawn for something else
  // and does not open one on every chat by itself.
  const drawn = ready && (!nothingWaiting || readError !== null)
  useLayoutEffect(() => {
    const tray = trayRef.current
    const pane = tray?.closest<HTMLElement>('.bc-workspace')
    if (!tray || !pane) return undefined
    // The transcript's row and the tray trade height one for one, so their sum
    // moves only when the pane, its header or the composer does.
    const transcriptRow = pane.querySelector<HTMLElement>('.bc-chat-split')
    const measure = () => {
      const chatPane = pane.clientHeight
      const sharedWithTranscript = tray.offsetHeight + (transcriptRow?.offsetHeight ?? 0)
      // Everything of the tray that is not its scrolling body: head, foot and
      // the line that says what is below.
      const headAndFoot = tray.offsetHeight - (bodyRef.current?.offsetHeight ?? 0)
      setPaneRoom((before) =>
        before &&
        before.chatPane === chatPane &&
        before.sharedWithTranscript === sharedWithTranscript &&
        before.headAndFoot === headAndFoot
          ? before
          : { chatPane, sharedWithTranscript, headAndFoot },
      )
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return undefined
    const observer = new ResizeObserver(measure)
    observer.observe(pane)
    observer.observe(tray)
    if (transcriptRow) observer.observe(transcriptRow)
    return () => observer.disconnect()
  }, [drawn])
  // What the next opening of this chat holds the room by. Measured where the tray's own
  // size is, so a tray that grew or was folded is remembered as it now stands.
  const savedHeight = useRef(rememberedHeight)
  useLayoutEffect(() => {
    if (!everyReadAnswered) return undefined
    const tray = trayRef.current
    const save = () => {
      const height = tray?.offsetHeight ?? 0
      if (savedHeight.current === height) return
      savedHeight.current = height
      saveTrayHeightOfSession(sessionId, height)
    }
    save()
    if (!tray || typeof ResizeObserver === 'undefined') return undefined
    const observer = new ResizeObserver(save)
    observer.observe(tray)
    return () => observer.disconnect()
  }, [everyReadAnswered, drawn, hidden, sessionId])

  const measureBelowTheFold = useCallback(() => {
    const body = bodyRef.current
    if (!body) {
      setBelowTheFold(null)
      return
    }
    const bodyTop = body.getBoundingClientRect().top - body.scrollTop
    const sections: TraySectionExtent[] = [...body.querySelectorAll<HTMLElement>('[data-tray-section]')].map(
      (element) => {
        const box = element.getBoundingClientRect()
        return {
          kind: element.dataset.traySection as TraySectionExtent['kind'],
          topPixels: box.top - bodyTop,
          bottomPixels: box.bottom - bodyTop,
        }
      },
    )
    setBelowTheFold(whatIsBelowTheFold(sections, { scrollTop: body.scrollTop, clientHeight: body.clientHeight }))
  }, [])
  // After every render: a pick, an edit field or a fold changes what fits.
  useLayoutEffect(measureBelowTheFold)

  if (!ready) {
    const room = expectedTrayRoom({
      hasOpenItems: chatHasOpenItems(api, sessionId),
      rememberedHeightPixels: rememberedHeight,
      hidden,
    })
    if (room === 'none') return null
    return (
      <section className="bc-tray bc-tray-room" style={room === 'line' ? undefined : { height: room }} aria-hidden>
        <div className="bc-tray-slim">
          <span className="bc-tray-button">Show</span>
        </div>
      </section>
    )
  }
  if (!drawn) return null

  const counts = {
    questions: questions.length,
    notices: notices.length,
    approvals: approvals.length,
    looseEnds: looseEnds.length,
    remarks: remarks.length,
  }

  if (hidden) {
    const hiddenLineCounts = trayHiddenLineCounts(counts)
    const hiddenLineWords = trayHiddenLineWords({
      approvalToolNames: approvals.map((hook) => hook.toolName || hook.event || 'tool call'),
      questionTitles: questions.map((question) => question.title),
      noticeTitles: notices.map((notice) => notice.title),
      looseEndTexts: looseEnds.map((looseEnd) => looseEnd.text),
      remarkTexts: remarks.map((remark) => remark.text),
    })
    return (
      <section ref={trayRef} className="bc-tray bc-tray-hidden" role="region" aria-label="Waiting on you">
        <div className="bc-tray-slim">
          <span className="bc-tray-mark" aria-hidden>?</span>
          {hiddenLineCounts.length > 0 && <b>{hiddenLineCounts.join(' · ')}</b>}
          {/* A failed read is said on the line itself. Hidden is how every tray
              starts, so an error kept for the open tray would never be seen,
              and that read failing can hide a question that blocks the session. */}
          {readError !== null ? (
            <span className="bc-tray-slim-words bc-tray-slim-error" role="alert">
              Couldn’t load this session’s questions: {readError}
            </span>
          ) : (
            <span className="bc-tray-slim-words">{hiddenLineWords}</span>
          )}
          <span className="bc-tray-spacer" />
          <button
            type="button"
            className="bc-tray-button"
            aria-expanded={false}
            onClick={() => chooseForThisChat({ trayShown: true })}
          >
            Show
          </button>
        </div>
      </section>
    )
  }

  const headCounts = trayHeadCounts(counts)

  const headSkip = skipFromHead(questions, view, currentQuestionId)
  const ownSkip = sectionsHaveOwnSkip(questions, view)
  const ownBoxIds = questionsWithOwnBox(questions, view)
  const questionOrApprovalWaiting = questions.length > 0 || approvals.length > 0
  const foldNotices = sectionIsFolded(choicesByPerson.noticesFolded ?? null, questionOrApprovalWaiting)
  const foldLooseEnds = sectionIsFolded(choicesByPerson.looseEndsFolded ?? null, questionOrApprovalWaiting)
  const foldRemarks = sectionIsFolded(choicesByPerson.remarksFolded ?? null, questionOrApprovalWaiting)
  const answeredCount = questions.filter((question) => answerTextOf(drafts[question.id]) !== '').length
  const bodyMaximumHeight =
    paneRoom === null
      ? undefined
      : trayBodyMaximumHeightPixels({
          chatPaneHeightPixels: paneRoom.chatPane,
          roomSharedWithTranscriptPixels: paneRoom.sharedWithTranscript,
          headAndFootHeightPixels: paneRoom.headAndFoot,
        })
  const soleQuestion = questions.length === 1 ? questions[0] : undefined
  const typedWords = draft.trim()

  const choiceRow = (question: Signal, option: SignalOption, index: number): JSX.Element => {
    const choiceValue = choiceValueOf(option)
    const answer = answerOf(question)
    const sends = sendsOnClick(question)
    const picked = answer.pickedOptionValues.includes(choiceValue)
    const editedWords = answer.editedTextByOptionValue[choiceValue]
    const takesSeveral = question.allowMultipleOptions
    const mark = sends ? null : (
      <span className={`bc-tray-choice-mark ${takesSeveral ? 'bc-tray-choice-mark-box' : 'bc-tray-choice-mark-radio'}`} aria-hidden>
        {picked && takesSeveral ? '✓' : ''}
      </span>
    )
    if (editing && editing.questionId === question.id && editing.choiceValue === choiceValue) {
      return (
        <div key={choiceValue} className="bc-tray-choice bc-tray-choice-editing">
          {mark}
          <input
            className="bc-tray-choice-field"
            value={editing.text}
            aria-label={`Edit “${option.label}”`}
            autoFocus
            onFocus={(event) => {
              const end = event.currentTarget.value.length
              event.currentTarget.setSelectionRange(end, end)
            }}
            onChange={(event) => setEditing({ ...editing, text: event.target.value })}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.preventDefault()
                commitEdit(question, option)
              } else if (event.key === 'Escape') {
                // Esc restores the row; it does not also hide the tray.
                event.preventDefault()
                event.stopPropagation()
                setEditing(null)
              }
            }}
          />
          <kbd className="bc-tray-key">esc</kbd>
          <button type="button" className="bc-tray-choice-use" disabled={busy} onClick={() => commitEdit(question, option)}>
            {sends ? 'Send' : 'Use'} ↵
          </button>
        </div>
      )
    }
    const numberKey = numberKeyQuestion?.id === question.id && index < 9 ? index + 1 : null
    return (
      <div
        key={choiceValue}
        className={`bc-tray-choice${picked && !sends ? ' bc-tray-choice-picked' : ''}${sends ? ' bc-tray-choice-sends' : ''}`}
      >
        <button
          type="button"
          className="bc-tray-choice-main"
          disabled={busy}
          aria-pressed={sends ? undefined : picked}
          onClick={() => chooseOption(question, option)}
        >
          {mark}
          <span className="bc-tray-choice-label">{editedWords ?? option.label}</span>
          {option.description !== '' && editedWords === undefined && (
            <span className="bc-tray-choice-detail">
              <SignalInlineMarkdown text={option.description} />
            </span>
          )}
          {editedWords !== undefined && <span className="bc-tray-edited">edited</span>}
        </button>
        {editedWords !== undefined && (
          <button
            type="button"
            className="bc-tray-link"
            disabled={busy}
            title={`Back to “${option.label}”`}
            onClick={() =>
              setAnswersByQuestionId({
                ...answersByQuestionId,
                [question.id]: answerAfterEditUndone(answer, choiceValue),
              })
            }
          >
            undo
          </button>
        )}
        <button
          type="button"
          className="bc-tray-choice-edit"
          disabled={busy}
          aria-label={`Edit “${option.label}”`}
          title="Edit this answer"
          onClick={() => setEditing({ questionId: question.id, choiceValue, text: editedWords ?? option.label })}
        >
          <PencilIcon />
        </button>
        {sends && <span className="bc-tray-choice-send" aria-hidden>➤</span>}
        {numberKey !== null && <kbd className="bc-tray-key bc-tray-number-key">{numberKey}</kbd>}
      </div>
    )
  }

  const questionSection = (question: Signal): JSX.Element => {
    const number = questions.indexOf(question) + 1
    const answer = answerOf(question)
    const answered = answerTextOf(drafts[question.id]) !== ''
    const composerIsItsAnswer = target.kind === 'question' && target.questionId === question.id && target.isItsOnlyAnswer
    const hasOwnBox = ownBoxIds.includes(question.id)
    const wordsPutAway = target.kind === 'question' && target.questionId === question.id ? '' : answer.words.trim()
    return (
      <div key={question.id} className="bc-tray-question" data-tray-section="question">
        <div className="bc-tray-question-title">
          {several && !oneAtATime && (
            <span className={`bc-tray-number${answered ? ' bc-tray-number-answered' : ''}`} aria-label={answered ? `Question ${number}, answered` : `Question ${number}`}>
              {answered ? '✓' : number}
            </span>
          )}
          <span className="bc-tray-question-words">
            <SignalInlineMarkdown text={question.title} />
          </span>
          {question.allowMultipleOptions && <small>pick any</small>}
          {ownSkip && (
            <button
              type="button"
              className="bc-tray-link bc-tray-question-skip"
              disabled={busy}
              title={questionsSkippedWith(questions, question.id).length > 1 ? 'Skips this question and the ones asked with it' : 'Skips this question'}
              onClick={() => void skip(questionsSkippedWith(questions, question.id))}
            >
              skip
            </button>
          )}
        </div>
        {question.body !== '' && (
          <div className="bc-tray-detail">
            <SignalBodyMarkdown text={question.body} />
          </div>
        )}
        {question.options.map((option, index) => choiceRow(question, option, index))}
        {composerIsItsAnswer && <p className="bc-tray-typed-below">↓ typed in the message box below</p>}
        {hasOwnBox && (
          <input
            className="bc-tray-own-box"
            value={answer.words}
            placeholder="Type your answer…"
            aria-label={`Answer to: ${question.title}`}
            disabled={busy}
            onChange={(event) =>
              setAnswersByQuestionId({ ...answersByQuestionId, [question.id]: { ...answer, words: event.target.value } })
            }
          />
        )}
        {!hasOwnBox && wordsPutAway !== '' && (
          <p className="bc-tray-words-put-away">
            <span>+ “{wordsPutAway}”</span>
            <button
              type="button"
              className="bc-tray-link"
              disabled={busy}
              onClick={() => setAnswersByQuestionId({ ...answersByQuestionId, [question.id]: { ...answer, words: '' } })}
            >
              remove
            </button>
          </p>
        )}
      </div>
    )
  }

  return (
    <section
      ref={trayRef}
      className="bc-tray"
      role="region"
      aria-label="Waiting on you"
      tabIndex={-1}
      onKeyDown={onTrayKeyDown}
    >
      <div className="bc-tray-head">
        <span className="bc-tray-mark" aria-hidden>?</span>
        <span className="bc-tray-head-words">{['Waiting on you', ...headCounts].join(' · ')}</span>
        <span className="bc-tray-spacer" />
        {several && (
          <span className="bc-tray-views" role="group" aria-label="Show the questions">
            {(['all', 'one_at_a_time'] as const).map((choice) => (
              <button
                key={choice}
                type="button"
                aria-pressed={view === choice}
                onClick={() => {
                  setView(choice)
                  saveQuestionTrayView(choice)
                }}
              >
                {choice === 'all' ? 'All' : 'One at a time'}
              </button>
            ))}
          </span>
        )}
        {questions.length > 0 && (
          <button type="button" className="bc-tray-link" disabled={busy} onClick={() => void skip(headSkip.questionIds)}>
            {headSkip.label}
          </button>
        )}
        {trayOffersCloseAll(closeAllSteps) && (
          <button
            type="button"
            className="bc-tray-link"
            disabled={busy}
            {...tooltip(closeAllHoverLabel(closeAllSteps))}
            onClick={() => void closer.run(closeAllSteps)}
          >
            {closer.progress !== null ? closeProgressWords('Closing', closer.progress) : 'Close all'}
          </button>
        )}
        <button type="button" className="bc-tray-button" aria-expanded onClick={hide}>
          Hide <kbd className="bc-tray-key">esc</kbd>
        </button>
      </div>

      <div ref={bodyRef} className="bc-tray-body" style={{ maxHeight: bodyMaximumHeight }} onScroll={measureBelowTheFold}>
        {/* Said out loud rather than swallowed. The parked calls below are still
            drawn, so this reports a degraded tray, not a dead one. */}
        {readError !== null && <p className="bc-tray-error">Couldn’t load this session’s questions: {readError}</p>}
        {sessionBriefs.error !== null && <p className="bc-tray-error">Couldn’t load this chat’s loose ends: {sessionBriefs.error}</p>}
        {orchestratorRemarks.error !== null && (
          <p className="bc-tray-error">Couldn’t load the orchestrator’s remarks: {orchestratorRemarks.error}</p>
        )}
        {closer.report !== null && (
          <p className="bc-tray-error" role="alert">
            {closer.report}
          </p>
        )}
        {/* Approvals first: a parked tool call is frozen mid-turn right now. */}
        {approvals.map((hook) => (
          <div key={hook.requestId} data-tray-section="approval" className="bc-tray-approval">
            <PermissionCard hook={hook} resolve={resolve} />
          </div>
        ))}
        {notices.length > 0 && (
          <TrayFold
            className="bc-tray-notices"
            folded={foldNotices}
            onToggle={() => chooseForThisChat({ noticesFolded: !foldNotices })}
            countWords={notices.length === 1 ? '1 notice' : `${notices.length} notices`}
            foldedWords={notices.map((notice) => notice.title).join(' · ')}
            action={
              <button
                type="button"
                className="bc-tray-link"
                disabled={busy}
                onClick={() => void clearNotices(notices.map((notice) => notice.id))}
              >
                Clear all
              </button>
            }
          >
            {notices.map((notice) => (
              <div key={notice.id} className="bc-tray-notice" data-tray-section="notice">
                <span className={`bc-tray-notice-tag${notice.severity === SIGNAL_SEVERITY_WARN ? ' bc-tray-notice-tag-warn' : ''}`}>
                  {notice.severity === SIGNAL_SEVERITY_WARN ? 'warn' : 'info'}
                </span>
                <div className="bc-tray-notice-words">
                  <SignalInlineMarkdown text={notice.title} />
                  {notice.body !== '' && (
                    <div className="bc-tray-detail">
                      <SignalBodyMarkdown text={notice.body} />
                    </div>
                  )}
                </div>
                <button
                  type="button"
                  className="bc-tray-notice-clear"
                  disabled={busy}
                  aria-label={`Clear the notice: ${notice.title}`}
                  title="Clear this notice"
                  onClick={() => void clearNotices([notice.id])}
                >
                  ✓
                </button>
              </div>
            ))}
          </TrayFold>
        )}
        {looseEnds.length > 0 && (
          <TrayFold
            className="bc-tray-loose-ends"
            folded={foldLooseEnds}
            onToggle={() => chooseForThisChat({ looseEndsFolded: !foldLooseEnds })}
            countWords={looseEnds.length === 1 ? '1 loose end' : `${looseEnds.length} loose ends`}
            foldedWords={looseEnds.map((looseEnd) => looseEnd.text).join(' · ')}
          >
            {looseEnds.map((looseEnd) => (
              <div key={looseEnd.id} className="bc-tray-loose-end" data-tray-section="loose_end">
                <LooseEndRow
                  looseEnd={looseEnd}
                  answerLooseEnd={sessionBriefs.answerLooseEnd}
                  dismissLooseEnd={sessionBriefs.dismissLooseEnd}
                />
              </div>
            ))}
          </TrayFold>
        )}
        {remarks.length > 0 && (
          <TrayFold
            className="bc-tray-remarks"
            folded={foldRemarks}
            onToggle={() => chooseForThisChat({ remarksFolded: !foldRemarks })}
            countWords={remarks.length === 1 ? '1 orchestrator remark' : `${remarks.length} orchestrator remarks`}
            foldedWords={remarks.map((remark) => remark.text).join(' · ')}
          >
            {remarks.map((remark) => (
              <div key={remark.id} className="bc-tray-remark" data-tray-section="remark">
                <RemarkRow remark={remark} closeRemark={orchestratorRemarks.close} />
              </div>
            ))}
          </TrayFold>
        )}
        {oneAtATime && (
          <div className="bc-tray-tabs" role="tablist" aria-label="Questions">
            {questions.map((question, index) => {
              const answered = answerTextOf(drafts[question.id]) !== ''
              const current = question.id === currentQuestionId
              const picks = pickedChoicesAsSent(question, answerOf(question)).join(', ')
              return (
                <button
                  key={question.id}
                  type="button"
                  role="tab"
                  aria-selected={current}
                  className={`bc-tray-tab${current ? ' bc-tray-tab-current' : ''}${answered ? ' bc-tray-tab-answered' : ''}`}
                  title={question.title}
                  onClick={() => setChosenQuestionId(question.id)}
                >
                  <span className="bc-tray-tab-number">{index + 1}{answered ? ' ✓' : ''}</span>
                  <span className="bc-tray-tab-words">{question.title}</span>
                  {answered && !current && picks !== '' && <i>{picks}</i>}
                </button>
              )
            })}
          </div>
        )}
        {questionsOnScreen.map(questionSection)}
      </div>
      {belowTheFold !== null && <div className="bc-tray-below">{belowTheFold}</div>}

      {sendError !== null && <p className="bc-tray-error bc-tray-send-error">Not sent: {sendError}</p>}
      {questions.length > 0 && (
        <div className="bc-tray-foot">
          {soleQuestion && !soleQuestion.allowMultipleOptions && soleQuestion.options.length > 0 && (
            <label className="bc-tray-pick-first">
              <input
                type="checkbox"
                checked={pickFirst}
                onChange={(event) => {
                  setPickFirst(event.target.checked)
                  savePickFirst(event.target.checked)
                }}
              />
              Pick first, send with the button
            </label>
          )}
          {several && <span>{answeredCount} of {questions.length} answered</span>}
          <span className="bc-tray-spacer" />
          {soleQuestion ? (
            <SendsPreview picks={pickedChoicesAsSent(soleQuestion, answerOf(soleQuestion))} words={typedWords} />
          ) : (
            <span>
              {typedWords !== '' && <WordsGoTo target={target} questions={questions} oneAtATime={oneAtATime} />}
              {oneAtATime ? 'Nothing is sent until the last step' : `Sends all ${questions.length} as one reply`}
            </span>
          )}
        </div>
      )}
    </section>
  )
}

/** For one question: what the button will send, so a pick made first is not a
 *  guess. Nothing while there is no pick, because typed words alone are plain
 *  to see in the box. */
function SendsPreview({ picks, words }: { picks: readonly string[]; words: string }): JSX.Element | null {
  if (picks.length === 0) return null
  return (
    <span className="bc-tray-sends">
      Sends <b>{picks.join(', ')}</b>
      {words !== '' && (
        <>
          {' + '}
          <span className="bc-tray-sends-words">“{words}”</span>
        </>
      )}
    </span>
  )
}

/** With several questions and words typed: which of them the words in the
 *  composer belong to, since a filled box no longer shows its placeholder. */
function WordsGoTo({
  target,
  questions,
  oneAtATime,
}: {
  target: ComposerTarget
  questions: readonly Signal[]
  oneAtATime: boolean
}): JSX.Element | null {
  if (target.kind === 'message') return null
  const where =
    target.kind === 'note'
      ? 'a note for the whole reply'
      : oneAtATime
        ? 'this question'
        : `question ${questions.findIndex((question) => question.id === target.questionId) + 1}`
  return <span className="bc-tray-words-go">Your words below: {where} · </span>
}

/** A section of the tray that blocks nothing — notices, loose ends, remarks —
 *  folded to one line of its count and its items' words, or open to its rows.
 *  `action` sits at the end of the line, folded or not. */
function TrayFold({
  className,
  folded,
  onToggle,
  countWords,
  foldedWords,
  action,
  children,
}: {
  className: string
  folded: boolean
  onToggle: () => void
  countWords: string
  foldedWords: string
  action?: ReactNode
  children: ReactNode
}): JSX.Element {
  return (
    <div className={className}>
      <div className="bc-tray-fold">
        <button type="button" className="bc-tray-fold-toggle" aria-expanded={!folded} onClick={onToggle}>
          <span className="bc-tray-fold-caret" aria-hidden>{folded ? '▸' : '▾'}</span>
          <b>{countWords}</b>
          {folded && <span className="bc-tray-fold-words">{foldedWords}</span>}
        </button>
        {action}
      </div>
      {!folded && children}
    </div>
  )
}

function PencilIcon(): JSX.Element {
  return (
    <svg viewBox="0 0 20 20" aria-hidden>
      <path d="M3.5 16.5l.8-3.6 8.9-8.9a1.7 1.7 0 0 1 2.4 0l.4.4a1.7 1.7 0 0 1 0 2.4l-8.9 8.9z" />
      <path d="M11.8 5.4l2.8 2.8" />
    </svg>
  )
}

/** A parked tool call answered once, allow or deny.
 *
 *  Reached by every permission gate, and by the one degraded case: a
 *  `user_input` park whose signal row was never written. Recording a signal is
 *  observational on the server — it must not block the park — so a failed write
 *  leaves a question with no record. It lands here rather than nowhere, because
 *  a parked call with no card freezes the session invisibly, and the raw input
 *  is at least the truth about what was asked. */
function PermissionCard({ hook, resolve }: { hook: PendingHook; resolve: ResolveFn }): JSX.Element {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const tool = hook.toolName || ''
  // Bash is the case where the raw JSON hides the one thing that matters. Every other
  // tool's input is shown as it arrived — this layer reshapes nothing.
  const command = tool === 'Bash' ? String(readField(hook.input, 'command') ?? '') : ''
  const preview =
    tool === 'Bash' ? command || '(empty command)' : JSON.stringify(hook.input ?? {}, null, 2)
  const isUnrecordedQuestion = hook.source === HOOK_SOURCE_USER_INPUT

  const decide = useCallback(
    async (behavior: 'allow' | 'deny') => {
      setBusy(true)
      setError(null)
      try {
        await resolve({ requestId: hook.requestId, behavior })
      } catch (e) {
        // resolve() puts the card back when the server refuses; say why, because the
        // tool call is still parked and the user has to answer it again.
        setError(e instanceof Error ? e.message : String(e))
      } finally {
        setBusy(false)
      }
    },
    [hook.requestId, resolve],
  )

  return (
    <div className="bc-pending-card">
      <div className="bc-pending-card-header">
        <strong className="bc-pending-tool">{tool || hook.event || 'tool call'}</strong>
        <span className="bc-pending-event">{hook.event}</span>
      </div>
      {isUnrecordedQuestion && (
        <p className="bc-pending-note">
          This question has no signal record, so it can only be allowed or denied here — not
          answered.
        </p>
      )}
      <pre className="bc-pending-input">{preview}</pre>
      <div className="bc-pending-actions">
        <button type="button" className="bc-pending-allow" disabled={busy} onClick={() => decide('allow')}>
          Allow once
        </button>
        <button type="button" className="bc-pending-deny" disabled={busy} onClick={() => decide('deny')}>
          Deny
        </button>
      </div>
      {error && <p className="bc-pending-error">{error}</p>}
    </div>
  )
}

/** Read one string-keyed field off a raw hook input without asserting its shape. */
function readField(input: unknown, key: string): unknown {
  if (!input || typeof input !== 'object') return undefined
  return (input as Record<string, unknown>)[key]
}
