import type { MouseEvent } from 'react'
import { voiceShortcutText } from '../../voice/voiceShortcut'
import type { ComposerVoice } from './useComposerVoice'

const iconProps = {
  className: 'bc-composer-btn-icon', viewBox: '0 0 24 24', 'aria-hidden': true,
  fill: 'none', stroke: 'currentColor', strokeWidth: 2.1, strokeLinecap: 'round', strokeLinejoin: 'round',
} as const

/** A press on a button takes the focus from the text box, and with it the
 *  cursor the words go to and a phone's keyboard. */
const keepFocusInTextBox = (event: MouseEvent) => event.preventDefault()

const platform = () => (typeof navigator === 'undefined' ? '' : navigator.platform)

const DICTATION_LABEL = {
  starting: 'Opening the microphone…',
  listening: 'Stop dictating',
  hearing: 'Stop dictating',
  finishing: 'Do not wait for the last words',
} as const

/** The two voice buttons beside the text box: one writes what is said, the
 *  other holds a conversation. Drawn only where the host gives voice routes. */
export function VoiceButtons({ voice, boxIsEmpty }: { voice: ComposerVoice; boxIsEmpty: boolean }) {
  if (!voice.available) return null
  const { dictation, talk } = voice
  const dictationLabel = dictation ? DICTATION_LABEL[dictation] : 'Dictate'
  const talkLabel = talk ? 'End the conversation' : 'Talk hands-free'
  return (
    <div className="bc-composer-voice" data-box={boxIsEmpty ? 'empty' : 'written'}>
      <button
        type="button"
        className="bc-voice-btn bc-voice-dictate"
        data-status={dictation ?? undefined}
        aria-pressed={dictation !== null}
        aria-label={dictationLabel}
        aria-keyshortcuts="Alt+M"
        title={`${dictationLabel} (${voiceShortcutText('dictate', platform())})`}
        onMouseDown={keepFocusInTextBox}
        onClick={voice.toggleDictation}
      >
        <MicrophoneIcon />
      </button>
      <button
        type="button"
        className="bc-voice-btn bc-voice-talk"
        aria-pressed={talk !== null}
        aria-label={talkLabel}
        aria-keyshortcuts="Alt+Shift+M"
        title={`${talkLabel} (${voiceShortcutText('talk', platform())})`}
        onMouseDown={keepFocusInTextBox}
        onClick={voice.toggleTalk}
      >
        <TalkIcon />
      </button>
    </div>
  )
}

const TALK_STATUS_WORDS = {
  starting: 'Opening the microphone…',
  listening: 'Listening',
  hearing: 'Hearing you',
  thinking: 'Thinking',
  speaking: 'Speaking',
} as const

/** What the person can do in each state, when there are no words to show. */
const TALK_STATUS_HINT = {
  starting: 'Allow the microphone if the browser asks.',
  listening: 'Say something.',
  hearing: '',
  thinking: '',
  speaking: 'Speak to stop.',
} as const

/** What Talk is doing, above the message box while it is on. */
export function TalkStrip({ voice }: { voice: ComposerVoice }) {
  const { talk } = voice
  if (!talk) return null
  const showsHeard = voice.heard !== '' && (talk === 'hearing' || talk === 'thinking')
  return (
    <div className="bc-talk-strip" data-status={talk} role="group" aria-label="Talk">
      <span className="bc-talk-meter" aria-hidden>
        <i /><i /><i /><i /><i />
      </span>
      <span className="bc-talk-status" role="status">{TALK_STATUS_WORDS[talk]}</span>
      <span className={showsHeard ? 'bc-talk-heard' : 'bc-talk-hint'}>{showsHeard ? voice.heard : TALK_STATUS_HINT[talk]}</span>
      <button
        type="button"
        className="bc-talk-read-aloud"
        aria-pressed={voice.readsAloud}
        aria-label="Read replies aloud"
        title={voice.readsAloud ? 'Replies are read aloud. Press to only write them.' : 'Replies are only written. Press to read them aloud.'}
        onMouseDown={keepFocusInTextBox}
        onClick={voice.toggleReadingAloud}
      >
        <SpeakerIcon on={voice.readsAloud} />
      </button>
      <button
        type="button"
        className="bc-talk-end"
        title="End the conversation (Esc)"
        onMouseDown={keepFocusInTextBox}
        onClick={voice.toggleTalk}
      >
        End
      </button>
    </div>
  )
}

/** What went wrong with the microphone or the voice server, until it is
 *  dismissed or voice is started again. */
export function VoiceProblem({ voice }: { voice: ComposerVoice }) {
  if (!voice.problem) return null
  return (
    <div className="bc-send-error bc-voice-problem" role="alert">
      <span>{voice.problem}</span>
      <button type="button" onClick={voice.dismissProblem} aria-label="Dismiss">✕</button>
    </div>
  )
}

/** What the empty message box says while somebody dictates, or null. */
export function dictationPlaceholder(dictation: ComposerVoice['dictation']): string | null {
  switch (dictation) {
    case null:
      return null
    case 'starting':
      return 'Opening the microphone…'
    case 'finishing':
      return 'Writing the last words…'
    default:
      return 'Listening…'
  }
}

function MicrophoneIcon() {
  return (
    <svg {...iconProps}>
      <rect x="9" y="3" width="6" height="11" rx="3" />
      <path d="M5.5 11.5a6.5 6.5 0 0 0 13 0M12 18v3" />
    </svg>
  )
}

function TalkIcon() {
  return (
    <svg {...iconProps}>
      <path d="M4 10v4M8 7v10M12 4v16M16 7v10M20 10v4" />
    </svg>
  )
}

function SpeakerIcon({ on }: { on: boolean }) {
  return (
    <svg {...iconProps}>
      <path d="M4 9.5v5h3.5L12 18.5v-13L7.5 9.5z" />
      {on ? <path d="M15.5 9a4.2 4.2 0 0 1 0 6M18 6.5a7.8 7.8 0 0 1 0 11" /> : <path d="M16 9.5l5 5M21 9.5l-5 5" />}
    </svg>
  )
}
