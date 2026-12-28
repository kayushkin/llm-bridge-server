import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { turnsFor, useChatContext, type TurnModel } from '@kayushkin/chat-core'
import { useBridgeConfig } from '../../context'
import { Dictation, type DictationStatus } from '../../voice/dictation'
import { DictationText, type TextWithCaret } from '../../voice/dictationText'
import { openBrowserMicrophone } from '../../voice/microphone'
import { replyMessagesOf } from '../../voice/replySnapshot'
import { BrowserSpeechOutput } from '../../voice/speechOutput'
import { TalkConversation, type TalkStatus } from '../../voice/talkConversation'
import { useVoiceSettings } from '../../voice/useVoiceSettings'
import { browserClock } from '../../voice/voiceClock'
import { VoiceIntakeClient } from '../../voice/voiceIntakeClient'
import { voiceShortcutOf } from '../../voice/voiceShortcut'
import { useScreenKeptOn } from '../../voice/useScreenKeptOn'

export interface ComposerVoiceOptions {
  sessionId: string | null
  /** The session a send from this new chat has just made. The pane moves onto
   *  it, and a conversation that began in the new chat goes on there. */
  sessionMadeHere: RefObject<string | null>
  /** The composer around the text box. The level meter reads `--bc-voice-level`
   *  from it, written here for every piece of sound without a render. */
  composer: RefObject<HTMLElement | null>
  textBox: RefObject<HTMLTextAreaElement | null>
  /** A phone's keyboard would cover the chat, so there the box is not focused. */
  focusTextBox: boolean
  draft: string
  setDraft: (text: string) => void
  turnRunning: boolean
  /** The chat waits for an answer or a permission. */
  waitsForPerson: boolean
  /** Sends a spoken thought the way the message box would. Answers null when
   *  it went, or why it did not. */
  sendSpokenWords: (words: string) => Promise<string | null>
}

export interface ComposerVoice {
  /** False on a host that gave no voice routes: nothing of this is drawn. */
  available: boolean
  /** Null while nobody dictates. */
  dictation: Exclude<DictationStatus, 'ended'> | null
  /** Null while Talk is off. */
  talk: Exclude<TalkStatus, 'ended'> | null
  /** What Talk last heard. */
  heard: string
  problem: string | null
  dismissProblem: () => void
  toggleDictation: () => void
  toggleTalk: () => void
  readsAloud: boolean
  toggleReadingAloud: () => void
  /** Ends a dictation and waits for its last words. False when the person left
   *  the chat or gave the dictation up meanwhile, so nothing should be sent. */
  finishDictation: () => Promise<boolean>
}

const LEVEL_VARIABLE = '--bc-voice-level'

/** Voice in the message box: dictation, which writes, and Talk, which sends and
 *  reads the replies aloud. Both live in `src/voice/`, with no React in them;
 *  this ties them to the open chat. One of the two at most is on. */
export function useComposerVoice(options: ComposerVoiceOptions): ComposerVoice {
  const { fetch: fetchFn, voiceBasePath } = useBridgeConfig()
  const { store } = useChatContext()
  const { settings, problem: settingsProblem, save: saveSettings } = useVoiceSettings()
  const { sessionId, draft, turnRunning, waitsForPerson } = options
  const available = voiceBasePath !== ''

  const [dictationStatus, setDictationStatus] = useState<DictationStatus>('ended')
  const [talk, setTalk] = useState<TalkConversation | null>(null)
  const [talkStatus, setTalkStatus] = useState<TalkStatus>('ended')
  const [heard, setHeard] = useState('')
  const [problem, setProblem] = useState<string | null>(null)

  const latest = useRef({ ...options, settings })
  latest.current = { ...options, settings }
  const dictation = useRef<{ running: Dictation; text: DictationText; givenUp: boolean } | null>(null)
  const talking = useRef<TalkConversation | null>(null)
  /** Where the caret belongs once the box has been drawn with these words. */
  const caretToPlace = useRef<TextWithCaret | null>(null)

  const showLevel = useCallback((level: number) => {
    latest.current.composer.current?.style.setProperty(LEVEL_VARIABLE, level.toFixed(3))
  }, [])

  const endTalk = useCallback(() => talking.current?.end(), [])

  /** Stops writing at once and forgets what is still on its way. */
  const giveUpDictation = useCallback(() => {
    if (!dictation.current) return
    dictation.current.givenUp = true
    dictation.current.running.cancel()
  }, [])

  const startDictation = useCallback(() => {
    endTalk()
    setProblem(null)
    const { textBox, draft: written, focusTextBox } = latest.current
    const box = textBox.current
    if (focusTextBox && box && document.activeElement !== box) {
      box.focus()
      box.setSelectionRange(written.length, written.length)
    }
    // With the box not in use there is no cursor to speak of: words go behind
    // what is there.
    const text = new DictationText(written, box && document.activeElement === box ? box.selectionEnd : written.length)
    const running = new Dictation({
      openMicrophone: openBrowserMicrophone,
      server: new VoiceIntakeClient(fetchFn, voiceBasePath),
      clock: browserClock,
      listener: {
        status: setDictationStatus,
        level: showLevel,
        problem: setProblem,
        words: (key, words) => {
          const current = latest.current.textBox.current
          const inUse = current !== null && document.activeElement === current
          const drawn = inUse && caretToPlace.current === null
            ? { selectionStart: current.selectionStart, selectionEnd: current.selectionEnd }
            : caretToPlace.current ?? { selectionStart: text.endOfDictation, selectionEnd: text.endOfDictation }
          const next = text.wordsHeard(key, words, drawn)
          if (inUse) caretToPlace.current = next
          latest.current.setDraft(next.text)
        },
      },
    })
    const record = { running, text, givenUp: false }
    dictation.current = record
    void running.ended.then(() => {
      if (dictation.current === record) dictation.current = null
    })
  }, [endTalk, fetchFn, showLevel, voiceBasePath])

  const toggleDictation = useCallback(() => {
    if (!dictation.current) startDictation()
    // A second press while the last words are still coming: do not wait.
    else if (dictation.current.running.status === 'finishing') giveUpDictation()
    else dictation.current.running.finish()
  }, [giveUpDictation, startDictation])

  const finishDictation = useCallback(async (): Promise<boolean> => {
    const record = dictation.current
    if (!record) return true
    record.running.finish()
    await record.running.ended
    return !record.givenUp
  }, [])

  // One voice for the page's life, reading each choice at the moment it speaks.
  const [speech] = useState(() => new BrowserSpeechOutput(() => latest.current.settings, browserClock))

  const toggleTalk = useCallback(() => {
    if (talking.current) {
      endTalk()
      return
    }
    dictation.current?.running.finish()
    setProblem(null)
    setHeard('')
    const started = new TalkConversation({
      openMicrophone: openBrowserMicrophone,
      server: new VoiceIntakeClient(fetchFn, voiceBasePath),
      clock: browserClock,
      speech,
      readsAloud: () => latest.current.settings.readAloud,
      send: (words) => latest.current.sendSpokenWords(words),
      listener: {
        status: (status) => {
          setTalkStatus(status)
          if (status === 'ended' && talking.current === started) {
            talking.current = null
            setTalk(null)
          }
        },
        words: setHeard,
        level: showLevel,
        problem: setProblem,
      },
    })
    talking.current = started
    setTalk(started)
  }, [endTalk, fetchFn, showLevel, speech, voiceBasePath])

  // The chat's own stream feeds the reading: every change of the open chat's
  // turns, as they are written.
  useEffect(() => {
    if (!talk) return
    let last: TurnModel | undefined
    const tell = () => {
      last = turnsFor(store.getState(), sessionId)
      talk.replyChanged({ messages: replyMessagesOf(last), running: turnRunning, waitsForPerson })
    }
    tell()
    return store.subscribe((state) => {
      if (turnsFor(state, sessionId) !== last) tell()
    })
  }, [talk, store, sessionId, turnRunning, waitsForPerson])

  useEffect(() => talk?.readingAloudChanged(), [talk, settings.readAloud])
  useScreenKeptOn(talk !== null)

  // What is said belongs to the chat it was said in. The one move that does not
  // end it is a new chat becoming the session its first message made.
  const previousSessionId = useRef(sessionId)
  useEffect(() => {
    const previous = previousSessionId.current
    previousSessionId.current = sessionId
    if (previous === sessionId) return
    setProblem(null)
    if (previous === null && sessionId === latest.current.sessionMadeHere.current) return
    giveUpDictation()
    endTalk()
  }, [sessionId, endTalk, giveUpDictation])
  useEffect(() => () => {
    giveUpDictation()
    endTalk()
  }, [endTalk, giveUpDictation])

  // The person's own edits move the places dictated words are written to. Every
  // way the box can change comes through the draft: typing, a picked reference,
  // a send that empties it.
  useLayoutEffect(() => {
    dictation.current?.text.textEdited(draft, latest.current.textBox.current?.selectionStart ?? draft.length)
    const caret = caretToPlace.current
    caretToPlace.current = null
    const box = latest.current.textBox.current
    if (caret && box && caret.text === draft && document.activeElement === box) {
      box.setSelectionRange(caret.selectionStart, caret.selectionEnd)
    }
  }, [draft])

  const talkIsOn = talk !== null
  const dictates = dictationStatus !== 'ended'
  useEffect(() => {
    if (!available) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || document.querySelector('dialog[open]')) return
      const pressed = voiceShortcutOf(event)
      if (pressed === 'dictate') toggleDictation()
      else if (pressed === 'talk') toggleTalk()
      else if (event.key === 'Escape' && talkIsOn) endTalk()
      else if (event.key === 'Escape' && dictates) toggleDictation()
      else return
      event.preventDefault()
      event.stopPropagation()
    }
    // Before anything else on the page, so Escape silences a reply whatever has
    // the focus.
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [available, dictates, endTalk, talkIsOn, toggleDictation, toggleTalk])

  return {
    available,
    dictation: dictationStatus === 'ended' ? null : dictationStatus,
    talk: talkIsOn && talkStatus !== 'ended' ? talkStatus : null,
    heard,
    problem: problem ?? (talkIsOn ? settingsProblem : null),
    dismissProblem: useCallback(() => setProblem(null), []),
    toggleDictation,
    toggleTalk,
    readsAloud: settings.readAloud,
    toggleReadingAloud: () => saveSettings({ ...settings, readAloud: !settings.readAloud }),
    finishDictation,
  }
}
