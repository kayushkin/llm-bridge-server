import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ClipboardEvent,
  type CSSProperties,
  type DragEvent,
  type KeyboardEvent,
  type RefObject,
} from 'react'
import { useChatContext, useConnState, useSessionStatus, type SessionFile, type useComposer } from '@kayushkin/chat-core'
import { SendOptions, sideCommand, useMessageQueue, useSideQuestions, type SendAction } from './SendOptions'
import { composerAutoGrowHeightPx } from './composerAutoGrow'
import { filesFromPaste, messageWithAttachedFiles, nameForPastedFile } from '../../sessionFileAttachments'
import { formatBytes } from '../../toolPayloadPreview'
import { sentBubblePlacement, sentBubbleText } from '../../composerSentBubble'
import { useMinimalChrome } from '../minimal/MinimalChromeContext'
import type { ComposerAnswering } from './QuestionTray'
import type { AttachToComposer } from './composerInbox'
import { useComposerReferencePicker } from './ComposerReferencePicker'
import { useComposerVoice } from './useComposerVoice'
import { dictationPlaceholder, TalkStrip, VoiceButtons, VoiceProblem } from './VoiceControls'

/** True when the main pointer is a finger, so focusing a text box raises an
 *  on-screen keyboard. */
function touchIsMainPointer(): boolean {
  return typeof window !== 'undefined' && window.matchMedia('(pointer: coarse)').matches
}

/** A file waiting in the composer to go out with the next send. `previewUrl` is an
 *  object URL for an image, revoked when the file leaves the tray. */
interface PendingAttachment {
  key: string
  file: File
  name: string
  previewUrl: string | null
}

/** How long a spoken thought waits for a send, an upload or the connection
 *  before it is put in the message box instead. */
const SPOKEN_WORDS_WAIT_MS = 15_000

/** Lets React draw what was just set, so the newest props and draft are read. */
const nextRender = (milliseconds = 0) => new Promise<void>((resolve) => { setTimeout(resolve, milliseconds) })

let nextAttachmentKey = 0
let nextSentBubbleKey = 0

interface ComposerProps {
  canFork?: boolean
  sessionId: string | null
  /** True while the SESSION is producing output, as the server reports it (the
   *  STREAMING_STATES set in Chat). This is not `composer.sending`, which
   *  only means "my own POST /send has not returned yet" and clears in about a
   *  second — reading it as "a turn is running" is what made Stop a flicker. */
  turnRunning: boolean
  /** True while the session waits for the person's answer or permission. Talk
   *  says so aloud when a turn ends that way. */
  waitsForPerson: boolean
  /** The pane's ONE `useComposer` instance, owned by Chat — its `error` is
   *  hook-local, and the turns pane's status slot renders it, so both must read
   *  the same instance (the `useSessionControls` rule again). */
  composer: ReturnType<typeof useComposer>
  /** Tells Chat which action `composer.error` now describes, so the status slot
   *  can phrase it ("couldn't stop — still running: …"). null clears the phrasing
   *  when a new action starts. */
  onFailedAction: (action: 'stop' | 'resume' | null) => void
  /** Set while the answer tray above is open on a question: this box is then
   *  the tray's text box and the one button sends the picks and the typed words
   *  together ("Answer"), or moves to the next question ("Next →"). Null, the
   *  composer sends an ordinary message. */
  answering?: ComposerAnswering | null
  /** Filled with the way to put files and words in this box from outside it. */
  attachRef?: RefObject<AttachToComposer | null>
}

/** Draft + optimistic send for the active (or pending/new) session. Enter sends,
 *  Shift+Enter inserts a newline. Mirrors bridge-ui's Composer DOM (bc-composer-wrap /
 *  bc-composer / bc-composer-input / bc-composer-actions / bc-composer-btn /
 *  bc-btn-stop) so it inherits the shared stylesheet.
 *
 *  Stop sits BESIDE Send rather than replacing it. The two verbs are not alternatives:
 *  a running turn is exactly when a user most often wants to redirect the model, and an
 *  exclusive ternary made Send unreachable for the whole turn. Submitting mid-turn
 *  interrupts first and then sends.
 *
 *  Which turn is "running" comes from `turnRunning` (the server-reported session state),
 *  NOT from `useComposer().sending`. `sending` is this client's own in-flight POST and
 *  clears in about a second, so a Stop button keyed on it appeared for a blink at the
 *  start of a turn and was gone for all the minutes the user might actually want it.
 *
 *  **The order is load-bearing.** `send()` is fire-and-forget optimistic (it does not
 *  return a promise), so the interrupt has to be awaited BEFORE it or the two race and
 *  the new message can reach the harness while the old turn still owns it.
 *
 *  `stop()` is a LOUD control (chat-core contract): it throws on a non-2xx (e.g. the
 *  409 the server returns while a tool still holds the turn) and sets `error` — it
 *  never optimistically fakes idle. We surface that failure inline instead of
 *  swallowing it, and a submit whose interrupt failed does NOT go on to send: the turn
 *  is demonstrably still running, so sending anyway is the race the await exists to stop.
 *
 *  Send is also refused while the session-list stream is not open (`useConnState`). The
 *  POST would still be accepted by the server, but nothing would carry the reply back,
 *  so the message would look lost.
 *
 *  Resume appears when the session's harness process is gone (`resumable` — see
 *  RESUMABLE_STATES in chat-core). It is NOT keyed on `paused`: nothing on this box
 *  emits `msg.SessionPaused`, so the "⏸ paused" label this component used to carry on
 *  its own had never once rendered, and a button behind the same flag would have been
 *  the same dead code with a click handler. `resume()` is LOUD like `stop()` — a
 *  refusal is shown, never swallowed into a fake-revived session.
 *
 *  **While the answer tray is open on a question (`answering`), the button
 *  answers instead of sending.** There used to be two buttons then — an Answer
 *  on the question's card that sent the picks with this box's text, and Send
 *  here, which sent only the text and left the picks behind. One button now
 *  sends both, and it does not interrupt first: an answer either goes to a tool
 *  call that is blocked on it or opens the session's next turn, and the server
 *  decides which. Hiding the tray (Esc) gives Send back.
 *
 *  **`#` and a few words name a record.** `useComposerReferencePicker` asks
 *  reference-store's search and lists what it finds above the box; while that
 *  list is open, Enter and Tab pick and Esc closes the list before anything
 *  else sees the key. A pick puts the record's id in the text, so the agent
 *  reads exactly what the chip names, and the record's chip shows above the box
 *  while its id is still there.
 *
 *  **Voice** (`useComposerVoice`) is drawn only where the host says where the
 *  voice routes are. Dictated words are typed into this box and nothing else
 *  about sending changes. A thought spoken in Talk takes the way a typed message
 *  takes, files, interrupt and answer tray included, and what is typed here
 *  stays. */
export default function Composer({ sessionId, canFork = false, turnRunning, waitsForPerson, composer, onFailedAction, answering = null, attachRef }: ComposerProps) {
  const { send, draft, setDraft, sending, stop, interrupting, resume, resuming, resumable } =
    composer
  const connState = useConnState()
  // 'open' is the only state in which updates are actually flowing: a dropped stream
  // goes back to 'connecting' for its backoff, and 'idle' is the pre-start window. So
  // the test is `=== 'open'`, never `!== 'closed'`.
  const connected = connState === 'open'
  const ref = useRef<HTMLTextAreaElement>(null)
  const sendOptionsButton = useRef<HTMLButtonElement>(null)
  const { api, store } = useChatContext()
  const statusKnown = useSessionStatus(sessionId) !== null
  const queue = useMessageQueue(sessionId, statusKnown ? turnRunning : undefined)
  const side = useSideQuestions(sessionId)
  const isSideQuestion = sideCommand.test(draft.trim())
  const [actionError, setActionError] = useState<string>()
  useEffect(() => setActionError(undefined), [sessionId, draft])
  const filePicker = useRef<HTMLInputElement>(null)
  const [attachments, setAttachments] = useState<PendingAttachment[]>([])
  const [uploading, setUploading] = useState(false)
  const [attachError, setAttachError] = useState<string | null>(null)
  // The message the last send took out of the box, for a host theme to animate leaving
  // (`.bc-composer-sent`, hidden by bridge-ui's stylesheet). It goes when its animation
  // ends, or is replaced by the next send's.
  const wrapRef = useRef<HTMLDivElement>(null)
  const [sentBubble, setSentBubble] = useState<{ key: number; text: string; placement: Record<string, string> } | null>(null)
  const showSentBubble = (text: string) => {
    const textBox = ref.current
    const wrapper = wrapRef.current
    if (!textBox || !wrapper) return
    setSentBubble({
      key: nextSentBubbleKey++,
      text,
      placement: sentBubblePlacement(textBox.getBoundingClientRect(), wrapper.getBoundingClientRect()),
    })
  }

  // True while a send from a new chat is creating its session and sharing files into
  // it. That send moves this pane onto the new session, and the files in the tray are
  // on their way into it, so the switch below must not drop them.
  const sendingFromNewChat = useRef(false)
  /** The session the last send from a new chat made. */
  const sessionMadeHere = useRef<string | null>(null)

  // Attachments belong to the session they were picked for. Switching away drops
  // them rather than sending them into whichever chat is opened next.
  useEffect(() => {
    return () => {
      if (sendingFromNewChat.current) return
      setAttachments((current) => {
        for (const attachment of current) {
          if (attachment.previewUrl) URL.revokeObjectURL(attachment.previewUrl)
        }
        return []
      })
      setAttachError(null)
    }
  }, [sessionId])

  const addFiles = (files: readonly File[], pasted: boolean) => {
    if (files.length === 0) return
    const now = new Date()
    setAttachError(null)
    setAttachments((current) => [
      ...current,
      ...files.map((file) => ({
        key: `attachment-${nextAttachmentKey++}`,
        file,
        name: pasted ? nameForPastedFile(file, now) : file.name,
        previewUrl: file.type.startsWith('image/') ? URL.createObjectURL(file) : null,
      })),
    ])
  }

  const removeAttachment = (key: string) => {
    setAttachments((current) => {
      const removed = current.find((attachment) => attachment.key === key)
      if (removed?.previewUrl) URL.revokeObjectURL(removed.previewUrl)
      return current.filter((attachment) => attachment.key !== key)
    })
  }

  // A file is shared into a session, and a new chat has none until its first send
  // creates it. The tray holds the files until then; `submit` shares them once the
  // session exists.
  const onPaste = (event: ClipboardEvent<HTMLTextAreaElement>) => {
    const { files, keepText } = filesFromPaste({
      files: event.clipboardData.files,
      types: Array.from(event.clipboardData.types),
    })
    if (!keepText) event.preventDefault()
    addFiles(files, true)
  }

  const onDrop = (event: DragEvent<HTMLDivElement>) => {
    if (event.dataTransfer.files.length === 0) return
    event.preventDefault()
    addFiles(Array.from(event.dataTransfer.files), false)
  }
  // Which-action-failed phrasing lives in Chat now (`onFailedAction`), because the
  // message renders in the turns pane's status slot, not here — this component only
  // reports which of its buttons the hook's `error` belongs to.

  // Focus the composer once per session, when the active session changes, so opening
  // a chat on a desktop lands the cursor in the input. Keyed on the session id (not
  // every render) so it doesn't steal focus back mid-typing.
  //
  // Not on a phone: focus there raises the on-screen keyboard, which covers half the
  // screen — over the session drawer while it is open, and over the thread the person
  // just opened to read. A phone is the minimal layout, or a touch screen as the main
  // pointer when the person forced the full layout; there the box waits for a tap.
  const { minimal } = useMinimalChrome()

  // The picture and file viewers hand over a picture and its notes here. The words go
  // after whatever is already in the box, and nothing is sent.
  useLayoutEffect(() => {
    if (!attachRef) return
    attachRef.current = (files, text) => {
      addFiles(files, false)
      if (text) setDraft(draft.trim() ? `${draft.trimEnd()}\n\n${text}` : text)
      if (!minimal && !touchIsMainPointer()) ref.current?.focus()
    }
    return () => { attachRef.current = null }
  })

  // `#` and a few words offer records to name; a pick puts the record's id in
  // the box (ComposerReferencePicker.tsx).
  const referencePicker = useComposerReferencePicker({ draft, setDraft, textBox: ref, sessionId })

  const focusedForSession = useRef<string | null>(null)
  useEffect(() => {
    if (sessionId && focusedForSession.current !== sessionId) {
      focusedForSession.current = sessionId
      if (minimal || touchIsMainPointer()) return
      ref.current?.focus()
    }
  }, [sessionId, minimal])

  const doStop = async () => {
    onFailedAction(null)
    try {
      await stop()
    } catch {
      // The hook already set `error` and did NOT mark the session idle. We only
      // report that this was a stop failure, for the status slot's phrasing.
      onFailedAction('stop')
    }
  }

  const doResume = async () => {
    onFailedAction(null)
    try {
      await resume()
    } catch {
      // LOUD, like stop(): the hook set `error` and did not pretend the session is
      // back. A 409 here means the process turned out to be alive after all; a 500
      // means the session is bound to no instance and cannot be respawned.
      onFailedAction('resume')
    }
  }

  /** The tray's send: the picks and this box's words go out together. Files
   *  waiting in the tray below are shared first and named in the words, as a
   *  send names them; a failed share sends nothing. Next shares nothing, since
   *  it only moves to another question. */
  const submitAnswer = async (answer: ComposerAnswering): Promise<void> => {
    if (!answer.canSubmit || answer.busy || !connected || uploading) return
    onFailedAction(null)
    if (answer.action === 'next' || attachments.length === 0) {
      const typed = draft
      const sent = await answer.submit(typed)
      if (sent && typed.trim() !== '') showSentBubble(sentBubbleText(typed, []))
      return
    }
    const toShare = attachments
    const typed = draft
    setUploading(true)
    setAttachError(null)
    try {
      const shared: SessionFile[] = []
      try {
        if (!sessionId) throw new Error('a question is answered in its session, and none is open')
        for (const attachment of toShare) {
          shared.push(await api.shareSessionFile(sessionId, attachment.file, attachment.name))
        }
      } catch (error) {
        const sharedCount = shared.length
        setAttachError(
          `${error instanceof Error ? error.message : String(error)}` +
            (sharedCount > 0 ? ` — ${sharedCount} of ${toShare.length} were shared before it failed, and nothing was sent` : ''),
        )
        setAttachments((current) => current.slice(sharedCount))
        return
      }
      for (const attachment of toShare) {
        if (attachment.previewUrl) URL.revokeObjectURL(attachment.previewUrl)
      }
      setAttachments([])
      const sent = await answer.submit(messageWithAttachedFiles(typed, shared))
      if (sent) showSentBubble(sentBubbleText(typed, toShare.map((attachment) => attachment.name)))
    } finally {
      setUploading(false)
    }
  }

  const disabled = (!draft.trim() && attachments.length === 0) || !connected || interrupting || sending || uploading || queue.saving
  const sideDisabled = !sessionId ? 'Open a chat before asking on the side' : attachments.length ? 'Side questions take text only' : side.pending ? 'Waiting for the side answer' : null
  const label = uploading ? 'Sharing…' : isSideQuestion ? 'Ask /btw' : turnRunning ? 'Interrupt' : 'Send'

  /** Interrupts a running turn when there is one, shares the waiting files, and
   *  sends. Answers null when the message went, or why it did not. */
  const sendMessage = async (text: string, { fork = false, spoken = false } = {}): Promise<string | null> => {
    // Clear the phrasing up front. `error` is now also set by a failed SEND — it
    // used to be swallowed — and a stale flag from an earlier stop or resume would
    // label the send's own message "couldn't stop".
    onFailedAction(null)
    // Mid-turn submit: interrupt, and only send once the interrupt has landed.
    if (turnRunning && !fork) {
      try {
        await stop(true)
      } catch (error) {
        // A stop that failed leaves the turn running. Sending now is the race the
        // await is here to prevent, so stop at the error the hook already surfaced.
        onFailedAction('stop')
        return error instanceof Error ? error.message : String(error)
      }
      onFailedAction(null)
    }
    const toShare = attachments
    // Only typed words leave the text box.
    if (!spoken) showSentBubble(sentBubbleText(text, toShare.map((attachment) => attachment.name)))
    // Share first, then send one message naming every file. The files go into the
    // session the send targets, which on a new chat exists only once `send` has
    // created it — so the sharing runs inside `send`, as its `prepareMessage`. A
    // failed share sends nothing and keeps the draft and the tray: half the files and
    // a message that names only some of them is worse than a second try.
    const prepareMessage = async (targetSessionId: string) => {
      if (sessionId === null) sessionMadeHere.current = targetSessionId
      if (toShare.length === 0) return text
      const shared: SessionFile[] = []
      try {
        for (const attachment of toShare) {
          shared.push(await api.shareSessionFile(targetSessionId, attachment.file, attachment.name))
        }
      } catch (error) {
        const sharedCount = shared.length
        setAttachError(
          `${error instanceof Error ? error.message : String(error)}` +
            (sharedCount > 0 ? ` — ${sharedCount} of ${toShare.length} were shared before it failed, and nothing was sent` : ''),
        )
        // The ones that did go up are in the session already; keep only the rest.
        setAttachments((current) => current.slice(sharedCount))
        throw error
      }
      for (const attachment of toShare) {
        if (attachment.previewUrl) URL.revokeObjectURL(attachment.previewUrl)
      }
      setAttachments([])
      return messageWithAttachedFiles(text, shared)
    }
    if (toShare.length === 0) return send(text, { fork, prepareMessage, keepDraft: spoken })
    setUploading(true)
    setAttachError(null)
    sendingFromNewChat.current = sessionId === null || fork
    try {
      return await send(text, { fork, prepareMessage, keepDraft: spoken })
    } finally {
      sendingFromNewChat.current = false
      setUploading(false)
    }
  }

  const submit = async (action: SendAction = isSideQuestion ? 'side' : 'send') => {
    if (answering) {
      await submitAnswer(answering)
      return
    }
    if (disabled) return
    setActionError(undefined)
    if (action === 'side') {
      const question = draft.trim().replace(sideCommand, '').trim()
      if (!question || sideDisabled) {
        setActionError(sideDisabled || 'Add a question after /btw.')
        return
      }
      side.ask(question)
      setDraft('')
      return
    }
    if (action === 'queue' && sessionId) {
      setUploading(attachments.length > 0)
      try {
        const files: SessionFile[] = []
        for (const item of attachments) files.push(await api.shareSessionFile(sessionId, item.file, item.name))
        const accepted = await queue.change({ action: 'add', message: messageWithAttachedFiles(draft, files) })
        if (!accepted) return
        if (store.getState().drafts.get(sessionId) === draft) setDraft('')
        for (const item of attachments) if (item.previewUrl) URL.revokeObjectURL(item.previewUrl)
        setAttachments(current => current.filter(item => !attachments.includes(item)))
      } catch (error) {
        if (store.getState().activeId === sessionId) setAttachError(error instanceof Error ? error.message : String(error))
      } finally {
        setUploading(false)
      }
      return
    }
    await sendMessage(draft, { fork: action === 'fork' })
  }

  // What async voice code reads after a wait: this render's own values are old
  // by then.
  const latest = useRef({ draft, setDraft, answering, connected, submit, submitAnswer, sendMessage, busy: false })
  latest.current = {
    draft, setDraft, answering, connected, submit, submitAnswer, sendMessage,
    busy: sending || interrupting || uploading || queue.saving || answering?.busy === true,
  }

  /** A thought spoken in Talk. While the answer tray has the box, it is the
   *  person's answer and goes the tray's way, with what is typed. */
  const sendSpokenWords = async (words: string): Promise<string | null> => {
    const putInBox = () => {
      const typed = latest.current.draft.trimEnd()
      latest.current.setDraft(typed === '' ? words : `${typed} ${words}`)
    }
    for (let waited = 0; latest.current.busy || !latest.current.connected; waited += 100) {
      if (waited >= SPOKEN_WORDS_WAIT_MS) {
        putInBox()
        return latest.current.connected
          ? 'The chat was still busy with your last message, so these words were not sent. They are in the message box.'
          : 'There is no connection to the server, so your words were not sent. They are in the message box.'
      }
      await nextRender(100)
    }
    if (latest.current.answering) {
      putInBox()
      await nextRender()
      const { answering: tray, draft: written, submitAnswer: answerNow } = latest.current
      if (!tray?.canSubmit) return 'The question could not be answered with your words. They are in the message box.'
      await answerNow(tray)
      await nextRender()
      return latest.current.draft === written ? 'Your answer was not sent. It is in the message box.' : null
    }
    const problem = await latest.current.sendMessage(words, { spoken: true })
    if (problem !== null) {
      await nextRender()
      // A send that failed puts its words in an empty box by itself.
      if (latest.current.draft !== words) putInBox()
    }
    return problem
  }

  const voice = useComposerVoice({
    sessionId,
    sessionMadeHere,
    composer: wrapRef,
    textBox: ref,
    focusTextBox: !minimal && !touchIsMainPointer(),
    draft,
    setDraft,
    turnRunning,
    waitsForPerson,
    sendSpokenWords,
  })

  const placeholder = !connected
    ? 'Waiting for the connection…'
    : (dictationPlaceholder(voice.dictation) ?? answering?.placeholder ?? 'Send a message...')

  // Auto-grow, so a long message is not composed through a one-line slit. Two details
  // are load-bearing:
  //
  //  - The reset to `0px` first. `scrollHeight` never reports smaller than the box it
  //    is measuring, so without the reset the textarea only ever grows and never comes
  //    back down when the draft is deleted.
  //  - `useLayoutEffect`, not `useEffect`. The measure-and-resize has to happen before
  //    the browser paints, or every keystroke that changes the line count paints once
  //    at the old height first and the box visibly jumps. ⚠️ Nothing in
  //    `e2e/chat-composer-autogrow.spec.ts` catches this one: swapping in `useEffect`
  //    was tried and the whole spec stayed green, because the difference is a single
  //    frame and every assertion there reads a settled height. Do not read the green
  //    suite as permission to change it.
  //
  // The CAP is not written here. `.bc-composer-input` carries `max-height: 220px` in
  // bridge-ui's stylesheet, which this page loads, so the browser clamps the inline
  // height we set and `overflow-y: auto` takes over past the cap. bridge-ui's own
  // Composer duplicates that number as `MAX_INPUT_PX` and then has to keep the two in
  // step by hand; reading nothing and letting the stylesheet decide leaves the cap in
  // one place.
  //
  // The placeholder counts as text, and on a phone the box narrows when Stop comes
  // and widens when Talk takes the voice buttons away, so all three are measured.
  //
  // `scrollHeight` excludes the border, and dash sets `box-sizing: border-box` on
  // everything (`src/index.css:55`), so the height we assign has to add the border back
  // or the box lands a border-width short of its own content and scrolls by that much
  // forever. The correction lives in bridge-ui as `composerAutoGrowHeightPx` and is
  // called rather than repeated: this page derived it independently, and the two other
  // composers on this fleet that derived it independently both got it wrong.
  //
  // The composer keeps its height while the box is measured. Without that the transcript
  // above grows into the room for a moment, the browser moves it up to fill the pane, and
  // it stays there: a reader at the end lost sight of the newest lines at the first key
  // typed into a long draft, and the pane stopped following new text.
  useLayoutEffect(() => {
    const el = ref.current
    const composer = wrapRef.current
    if (!el || !composer) return
    const computed = window.getComputedStyle(el)
    composer.style.minHeight = `${composer.getBoundingClientRect().height}px`
    el.style.height = '0px'
    el.style.height = `${composerAutoGrowHeightPx({
      scrollHeight: el.scrollHeight,
      boxSizing: computed.boxSizing,
      borderTopWidth: computed.borderTopWidth,
      borderBottomWidth: computed.borderBottomWidth,
    })}px`
    composer.style.minHeight = ''
  }, [draft, placeholder, turnRunning, voice.talk === null])

  /** A send while the person dictates waits for the last words, then takes the
   *  whole text. */
  const sendWaitsForDictation = useRef(false)
  const submitWhatWasSaid = async (action?: SendAction) => {
    if (sendWaitsForDictation.current) return
    if (voice.dictation) {
      sendWaitsForDictation.current = true
      const heardToTheEnd = await voice.finishDictation()
      await nextRender()
      sendWaitsForDictation.current = false
      if (!heardToTheEnd) return
    }
    await latest.current.submit(action)
  }

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // The record picker goes first: while its list is open, Enter picks and
    // Esc closes the list rather than the answer tray.
    if (referencePicker.handleKeyDown(e)) return
    if (e.altKey && e.key === 'ArrowDown' && sendOptionsButton.current) {
      e.preventDefault()
      sendOptionsButton.current.click()
      return
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault()
      void submitWhatWasSaid()
    } else if (e.key === 'Escape' && answering) {
      // Esc folds the tray to its one line, and this box sends a message again.
      e.preventDefault()
      answering.hide()
    }
  }

  return (
    <div ref={wrapRef} className="bc-composer-wrap" onDragOver={(event) => event.preventDefault()} onDrop={onDrop}>
      {sentBubble && (
        <div
          key={sentBubble.key}
          className="bc-composer-sent"
          aria-hidden
          style={sentBubble.placement as CSSProperties}
          onAnimationEnd={(event) => {
            if (event.target === event.currentTarget) setSentBubble(null)
          }}
        >
          {sentBubble.text}
        </div>
      )}
      {/* No status row here anymore: paused/stopped/disconnected/error render in the
          turns pane's SessionStatusLine — one slot, one style, no second thing popping
          layout above the composer. The attachment tray is the exception: an upload
          refusal belongs to the files it is about, beside them. */}
      {(attachments.length > 0 || attachError) && (
        <div className="bc-attach-tray">
          {attachments.map((attachment) => (
            <div key={attachment.key} className="bc-attach-chip" title={attachment.name}>
              {attachment.previewUrl ? (
                <img className="bc-attach-chip-preview" src={attachment.previewUrl} alt="" />
              ) : (
                <span aria-hidden>📄</span>
              )}
              <span className="bc-attach-chip-name">{attachment.name}</span>
              <span className="bc-attach-chip-size">{formatBytes(attachment.file.size)}</span>
              <button
                type="button"
                className="bc-attach-chip-remove"
                onClick={() => removeAttachment(attachment.key)}
                disabled={uploading}
                aria-label={`Remove ${attachment.name}`}
              >
                ✕
              </button>
            </div>
          ))}
          {attachError && <div className="bc-attach-error">Couldn’t share: {attachError}</div>}
        </div>
      )}
      {side.panel}
      <VoiceProblem voice={voice} />
      {(actionError || queue.queue?.problem || (queue.queue && queue.problem)) && !queue.managing && (
        <div className="bc-send-error" role="alert">{actionError || queue.queue?.problem || queue.problem}</div>
      )}
      {referencePicker.pickedChips}
      {referencePicker.menu}
      <TalkStrip voice={voice} />
      <div className="bc-composer" data-answering={answering ? answering.action : undefined}>
        <input
          ref={filePicker}
          type="file"
          multiple
          hidden
          onChange={(event) => {
            addFiles(Array.from(event.target.files ?? []), false)
            // Cleared so picking the same file again still fires onChange.
            event.target.value = ''
          }}
        />
        <button
          type="button"
          className="bc-composer-attach"
          onClick={() => filePicker.current?.click()}
          disabled={uploading}
          aria-label="Attach files"
          title="Attach files — or paste or drop them here"
        >
          <AttachIcon />
        </button>
        {/* The textarea stays editable while disconnected: only the send is impossible,
            and disabling the box would throw away a draft over a reconnect that usually
            lasts a second. */}
        <textarea
          ref={ref}
          className="bc-composer-input"
          value={draft}
          onChange={(e) => {
            setDraft(e.target.value)
            referencePicker.onTextChanged(e.target.value, e.target.selectionStart)
          }}
          onSelect={(e) => referencePicker.onCaretMoved(e.currentTarget.value, e.currentTarget.selectionStart)}
          onBlur={referencePicker.onBlur}
          {...(referencePicker.available ? referencePicker.textBoxAria : {})}
          onKeyDown={onKeyDown}
          onPaste={onPaste}
          placeholder={placeholder}
          rows={1}
        />
        <VoiceButtons voice={voice} boxIsEmpty={draft === '' && attachments.length === 0} />
        <div className="bc-composer-actions">
          {answering ? (
            <button
              className="bc-composer-btn bc-composer-send bc-composer-answer"
              onClick={() => void submitWhatWasSaid()}
              aria-label={uploading ? 'Sharing…' : answering.buttonLabel}
              disabled={!answering.canSubmit || answering.busy || !connected || uploading}
              title={
                !connected
                  ? 'Not connected'
                  : answering.action === 'next'
                    ? 'Keep this answer and go to the next question'
                    : 'Send your picks and these words as the answer'
              }
            >
              <SendIcon />
              <span className="bc-composer-btn-label">{uploading ? 'Sharing…' : answering.buttonLabel}</span>
            </button>
          ) : (
            <div className="bc-send-group">
              <button type="button" className="bc-composer-btn bc-composer-send"
                onClick={() => void submitWhatWasSaid()}
                aria-label={isSideQuestion ? 'Ask /btw' : uploading ? 'Sharing…' : 'Send'}
                disabled={disabled}
                title={!connected ? 'Not connected' : isSideQuestion ? 'Ask on the side' :
                  turnRunning ? 'Send (interrupts the running turn first)' : 'Send'}>
                <SendIcon />
                <span className="bc-composer-btn-label">{label}</span>
              </button>
              {sessionId && <SendOptions key={sessionId} controls={queue} running={turnRunning}
                arrow={sendOptionsButton} focusDraft={() => ref.current?.focus()}
                disabled={disabled} canFork={canFork} sideDisabled={sideDisabled}
                onPick={action => void submitWhatWasSaid(action === 'send' && isSideQuestion ? 'side' : action)}/>}
            </div>
          )}
          {turnRunning && (
            <button
              className="bc-composer-btn bc-btn-stop"
              onClick={() => void doStop()}
              disabled={interrupting}
              title="Interrupt the running turn"
              aria-label={interrupting ? 'Stopping…' : 'Stop'}
            >
              <StopIcon />
              <span className="bc-composer-btn-label">{interrupting ? 'Stopping…' : 'Stop'}</span>
            </button>
          )}
          {/* Resume sits BESIDE Send rather than replacing it, for the same reason Stop
              does: sending to a stopped session already revives it (the server starts a
              process when its registry has none), so hiding Send here would remove the
              shorter path to the same place. Resume is for bringing a session back
              WITHOUT putting words in its mouth. */}
          {resumable && (
            <button
              className="bc-composer-btn bc-btn-resume"
              onClick={() => void doResume()}
              disabled={resuming}
              title="Start this session's harness process again"
              aria-label={resuming ? 'Resuming…' : 'Resume'}
            >
              <ResumeIcon />
              <span className="bc-composer-btn-label">{resuming ? 'Resuming…' : 'Resume'}</span>
            </button>
          )}
        </div>
      </div>
    </div>
  )
}

// Each action button carries an icon and a word. The stylesheet shows the word on a
// wide screen and only the icon on a phone, where the text box needs the width.
const composerIconProps = { className: 'bc-composer-btn-icon', viewBox: '0 0 24 24', 'aria-hidden': true } as const

function AttachIcon() {
  return (
    <svg {...composerIconProps} fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
      <path d="M12 5v14M5 12h14" />
    </svg>
  )
}

function SendIcon() {
  return (
    <svg {...composerIconProps} fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
      <path d="M12 19V5M5.5 11.5L12 5l6.5 6.5" />
    </svg>
  )
}

function StopIcon() {
  return (
    <svg {...composerIconProps} fill="currentColor">
      <rect x="6.5" y="6.5" width="11" height="11" rx="2" />
    </svg>
  )
}

function ResumeIcon() {
  return (
    <svg {...composerIconProps} fill="currentColor">
      <path d="M8 5.5v13l10.5-6.5z" />
    </svg>
  )
}
