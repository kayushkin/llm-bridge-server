import type { VoiceClock } from './voiceClock'

/** What becomes of one piece of text given to be read aloud. Exactly one of
 *  `finished` and `failed` comes, unless `stop` was called first. */
export interface SpokenPieceListener {
  started(): void
  finished(): void
  failed(message: string): void
}

/** A voice that reads aloud. The browser's own is the only one so far; a
 *  better one takes its place by doing these four things. */
export interface SpeechOutput {
  /** Read this after whatever is already waiting. */
  say(text: string, listener: SpokenPieceListener): void
  /** Be silent at once and forget what waits. */
  stop(): void
  /** Called within the click that starts a conversation: a phone's browser
   *  lets a page speak only once it has done so inside a tap. */
  unlock(): void
  /** Plain words for why it cannot read aloud, or null when it can. */
  unavailable(): string | null
}

export interface BrowserVoiceChoice {
  /** The voice's `voiceURI`, or null for the browser's own choice. */
  voiceUri: string | null
  /** 1 is the voice's ordinary speed. */
  rate: number
}

/** Slower than anyone speaks, so it only ever ends a sentence that is stuck. */
const LONGEST_MS_A_CHARACTER = 140
const LONGEST_MS_TO_BEGIN = 5_000

interface PieceToSay {
  text: string
  listener: SpokenPieceListener
}

/** The browser's speechSynthesis. It is old and each browser has its own ways:
 *  Chrome can lose the event that says a sentence ended, throws a sentence away
 *  when the page drops its last reference to it, and calls a stop an error.
 *  This hides those. It hands the browser one sentence at a time, since a
 *  browser prepares none in advance and a stuck one would hold up the rest. */
export class BrowserSpeechOutput implements SpeechOutput {
  private readonly waiting: PieceToSay[] = []
  private speaking: { utterance: SpeechSynthesisUtterance; cancelWatch: () => void } | null = null

  private readonly voice: () => BrowserVoiceChoice
  private readonly clock: VoiceClock

  constructor(voice: () => BrowserVoiceChoice, clock: VoiceClock) {
    this.voice = voice
    this.clock = clock
  }

  unavailable(): string | null {
    return typeof speechSynthesis === 'undefined' ? 'This browser cannot read aloud.' : null
  }

  unlock(): void {
    if (this.unavailable()) return
    const silence = new SpeechSynthesisUtterance(' ')
    silence.volume = 0
    speechSynthesis.speak(silence)
  }

  say(text: string, listener: SpokenPieceListener): void {
    const problem = this.unavailable()
    if (problem) {
      listener.failed(problem)
      return
    }
    this.waiting.push({ text, listener })
    this.sayNext()
  }

  stop(): void {
    this.waiting.length = 0
    this.speaking?.cancelWatch()
    this.speaking = null
    if (!this.unavailable()) speechSynthesis.cancel()
  }

  private sayNext(): void {
    if (this.speaking) return
    const piece = this.waiting.shift()
    if (!piece) return
    const { voiceUri, rate } = this.voice()
    const utterance = new SpeechSynthesisUtterance(piece.text)
    const voice = voiceUri === null ? undefined : speechSynthesis.getVoices().find((each) => each.voiceURI === voiceUri)
    if (voice) {
      utterance.voice = voice
      utterance.lang = voice.lang
    }
    utterance.rate = rate
    /** Acts for this sentence only while it is the one being read. */
    const settle = (tell: () => void) => {
      if (this.speaking?.utterance !== utterance) return
      this.speaking.cancelWatch()
      this.speaking = null
      tell()
      this.sayNext()
    }
    utterance.onstart = () => {
      if (this.speaking?.utterance === utterance) piece.listener.started()
    }
    utterance.onend = () => settle(() => piece.listener.finished())
    utterance.onerror = (event) => settle(() => {
      if (event.error === 'canceled' || event.error === 'interrupted') piece.listener.finished()
      else piece.listener.failed(speechProblemText(event.error))
    })
    const longest = LONGEST_MS_TO_BEGIN + (piece.text.length * LONGEST_MS_A_CHARACTER) / rate
    const cancelWatch = this.clock.after(longest, () => settle(() => {
      // The browser lost it, and would hold everything behind it.
      speechSynthesis.cancel()
      piece.listener.finished()
    }))
    this.speaking = { utterance, cancelWatch }
    speechSynthesis.speak(utterance)
  }
}

function speechProblemText(error: string): string {
  switch (error) {
    case 'not-allowed':
      return 'The browser would not read aloud until you press something on this page.'
    case 'voice-unavailable':
    case 'language-unavailable':
      return 'The voice chosen in Settings is not on this device any more.'
    default:
      return `The browser could not read aloud (${error}).`
  }
}
