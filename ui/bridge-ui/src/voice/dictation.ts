import type { Microphone, OpenMicrophone } from './microphone'
import { loudnessOf, meterLevelOf } from './soundLevel'
import type { VoiceClock } from './voiceClock'
import { messageOf, VoiceUtterance, type VoiceServer } from './voiceUtterance'

export type DictationStatus =
  /** The browser is opening the microphone, or asking whether it may. */
  | 'starting'
  | 'listening'
  /** Somebody is speaking. */
  | 'hearing'
  /** The microphone is off and the last words are still coming. */
  | 'finishing'
  | 'ended'

export interface DictationListener {
  status(status: DictationStatus): void
  /** Words for one piece of speech. The next ones for `key` replace them. */
  words(key: string, text: string): void
  /** How loud it is now, 0 to 1. */
  level(level: number): void
  /** Something went wrong, in words for the person. */
  problem(message: string): void
}

/** Somebody who has said nothing for this long has stopped dictating. Long
 *  enough to think of the next sentence, or to type a word by hand. */
const QUIET_ENDS_DICTATION_MS = 15_000

export interface DictationOptions {
  openMicrophone: OpenMicrophone
  server: VoiceServer
  clock: VoiceClock
  listener: DictationListener
}

/** Dictation into the message box: the microphone is open until the person
 *  presses again or has stopped talking. The server ends no dictation for a
 *  pause, so the quiet is measured here.
 *
 *  It does end a recording that has run for minutes. That is no reason to stop
 *  writing down what somebody is still saying, so then a new utterance takes
 *  over, on the same microphone. */
export class Dictation {
  private readonly options: DictationOptions
  private statusNow: DictationStatus = 'starting'
  private microphone: Microphone | null = null
  private utterance: VoiceUtterance | null = null
  private utterancesOpen = 0
  private utterancesMade = 0
  private cancelQuietWatch = () => {}
  private resolveEnded!: () => void
  /** Resolves when the last word has come, or none will. */
  readonly ended: Promise<void>

  constructor(options: DictationOptions) {
    this.options = options
    this.ended = new Promise((resolve) => { this.resolveEnded = resolve })
    void this.start()
  }

  get status(): DictationStatus {
    return this.statusNow
  }

  /** The person pressed the button again. The last words still come. */
  finish(): void {
    if (this.statusNow === 'ended' || this.statusNow === 'finishing') return
    if (this.statusNow === 'starting') {
      this.end()
      return
    }
    this.closeMicrophone()
    this.show('finishing')
    this.utterance?.stop('user')
  }

  /** The person left: nothing more is written. */
  cancel(): void {
    if (this.statusNow === 'ended') return
    this.utterance?.cancel()
    this.end()
  }

  private async start(): Promise<void> {
    this.options.listener.status('starting')
    let microphone: Microphone
    try {
      microphone = await this.options.openMicrophone({
        sound: (samples) => this.soundHeard(samples),
        lost: (problem) => {
          this.options.listener.problem(problem)
          this.finish()
        },
      })
    } catch (error) {
      if (this.statusNow === 'ended') return
      this.options.listener.problem(messageOf(error))
      this.end()
      return
    }
    if (this.statusNow === 'ended' || this.statusNow === 'finishing') {
      microphone.close()
      return
    }
    this.microphone = microphone
    if (!this.utterance) this.openUtterance()
  }

  private soundHeard(samples: Int16Array): void {
    if (this.statusNow === 'ended' || this.statusNow === 'finishing') return
    this.options.listener.level(meterLevelOf(loudnessOf(samples)))
    // The first sound can arrive before the microphone's own promise resolves.
    if (!this.utterance) this.openUtterance()
    this.utterance!.addSound(samples)
  }

  private openUtterance(): void {
    const number = ++this.utterancesMade
    this.utterancesOpen++
    let current = true
    const utterance: VoiceUtterance = new VoiceUtterance({
      server: this.options.server,
      clock: this.options.clock,
      purpose: 'dictation',
      listener: {
        hearing: (speech) => {
          if (!current || (this.statusNow !== 'listening' && this.statusNow !== 'hearing')) return
          this.show(speech ? 'hearing' : 'listening')
          if (speech) this.cancelQuietWatch()
          else this.watchForQuiet()
        },
        partialTranscript: (index, text) => this.options.listener.words(`${number}:${index}`, text),
        transcript: (index, text) => this.options.listener.words(`${number}:${index}`, text),
        problem: (message) => this.options.listener.problem(message),
        stopRequested: (reason) => {
          current = false
          if (reason === 'max_duration' && this.microphone) {
            this.openUtterance()
            utterance.stop(reason)
            return
          }
          this.closeMicrophone()
          this.show('finishing')
          utterance.stop(reason)
        },
        ended: (problem) => {
          current = false
          this.utterancesOpen--
          if (problem !== null) this.options.listener.problem(problem)
          if (this.utterance === utterance && this.statusNow !== 'finishing') {
            // It ended by itself, so nothing said from here on would be heard.
            this.closeMicrophone()
          }
          if (this.utterancesOpen === 0) this.end()
        },
      },
    })
    this.utterance = utterance
    this.show('listening')
    this.watchForQuiet()
  }

  private watchForQuiet(): void {
    this.cancelQuietWatch()
    this.cancelQuietWatch = this.options.clock.after(QUIET_ENDS_DICTATION_MS, () => this.finish())
  }

  private closeMicrophone(): void {
    this.cancelQuietWatch()
    this.microphone?.close()
    this.microphone = null
    this.options.listener.level(0)
  }

  private end(): void {
    if (this.statusNow === 'ended') return
    this.closeMicrophone()
    this.show('ended')
    this.resolveEnded()
  }

  private show(status: DictationStatus): void {
    if (this.statusNow === status && status !== 'starting') return
    this.statusNow = status
    this.options.listener.status(status)
  }
}
