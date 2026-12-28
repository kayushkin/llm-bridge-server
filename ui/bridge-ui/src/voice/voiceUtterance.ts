import { AudioStreamUploader, VoiceServerRefusal } from './audioStreamUploader'
import { millisecondsOfSamples, RecordedAudio } from './recordedAudio'
import { waitOn, type VoiceClock } from './voiceClock'
import type { UtteranceEvent, UtterancePurpose, VoiceIntakeClient } from './voiceIntakeClient'

/** What one utterance tells whoever opened it. After `ended` it says nothing. */
export interface UtteranceListener {
  hearing(speech: boolean): void
  /** The words so far in a piece of speech still being spoken. */
  partialTranscript(index: number, text: string): void
  /** A finished piece. Each index comes once. Empty: sound, and no words. */
  transcript(index: number, text: string): void
  /** The server wants no more sound. The microphone's owner decides what is
   *  next and calls `stop` with this reason. */
  stopRequested(reason: string): void
  /** Something went wrong, such as a piece that could not be transcribed, and
   *  the utterance goes on. */
  problem(message: string): void
  /** Nothing more is coming. `problem` says what cut it short, or null. */
  ended(problem: string | null): void
}

export type VoiceServer = Pick<VoiceIntakeClient, 'createUtterance' | 'sendAudio' | 'stop' | 'cancel' | 'events'>

/** How long to wait for the last words once everything is sent. */
const LAST_WORDS_WAIT_MS = 12_000
const CREATE_TRIES = 3
const EVENTS_RETRY_WAIT_MS = 500
const EVENTS_TRIES = 5

export interface VoiceUtteranceOptions {
  server: VoiceServer
  clock: VoiceClock
  listener: UtteranceListener
  /** What the microphone heard just before, if it was already open. */
  earlierSound?: Int16Array
  purpose: UtterancePurpose
}

/** One utterance, from the first sound to the last word: made on the server,
 *  its events followed, its sound sent. Sound added before the server has
 *  answered waits here, so the first words are never lost to the round trip.
 *  Everything after `cancel` is silent. */
export class VoiceUtterance {
  private readonly options: VoiceUtteranceOptions
  private readonly audio = new RecordedAudio()
  private readonly uploader: AudioStreamUploader
  private readonly eventsAborter = new AbortController()
  private readonly speechStartedAtMs: number
  private readonly created: Promise<string>
  private createdId: string | null = null
  private stopping = false
  private over = false
  private readonly finishedIndexes = new Set<number>()

  constructor(options: VoiceUtteranceOptions) {
    this.options = options
    const { server, clock, earlierSound } = options
    // Whole milliseconds: the server refuses a fraction.
    this.speechStartedAtMs = Math.round(clock.now() - (earlierSound ? millisecondsOfSamples(earlierSound.length) : 0))
    if (earlierSound) this.audio.add(earlierSound)
    this.created = this.create()
    this.uploader = new AudioStreamUploader({
      audio: this.audio,
      clock,
      sendChunk: async (offset, chunk) => server.sendAudio(await this.created, offset, chunk),
    })
    this.created.then(
      (utteranceId) => {
        if (this.over) return
        // The events are asked for before the sound is sent, so nothing the
        // first word causes can come before there is anyone to hear it.
        void this.followEvents(utteranceId)
        this.uploader.audioAdded()
      },
      (error: unknown) => this.end(messageOf(error)),
    )
    this.uploader.whenFailed((error) => this.end(messageOf(error)))
  }

  /** Whether words may still come. */
  get isOver(): boolean {
    return this.over
  }

  addSound(samples: Int16Array): void {
    if (this.stopping || this.over) return
    this.audio.add(samples)
    if (this.createdId !== null) this.uploader.audioAdded()
  }

  /** The microphone has stopped, for this reason. The last words still come,
   *  then `ended`. */
  stop(reason: string): void {
    if (this.stopping || this.over) return
    this.stopping = true
    void this.finish(reason)
  }

  /** Throw it all away, here and on the server. */
  cancel(): void {
    if (this.over) return
    this.over = true
    this.uploader.abandon()
    this.eventsAborter.abort()
    // Told to the server even if it has yet to answer the create.
    this.created
      .then((utteranceId) => this.options.server.cancel(utteranceId))
      .catch((error: unknown) => console.warn('[voice] could not cancel an utterance:', messageOf(error)))
  }

  private async create(): Promise<string> {
    const { server, clock, purpose } = this.options
    const clientUtteranceId = crypto.randomUUID()
    for (let attempt = 1; ; attempt++) {
      try {
        this.createdId = await server.createUtterance({
          clientUtteranceId,
          speechStartedAtMs: this.speechStartedAtMs,
          purpose,
        })
        return this.createdId
      } catch (error) {
        if (error instanceof VoiceServerRefusal || attempt === CREATE_TRIES) throw error
        await waitOn(clock, 250 * attempt)
      }
    }
  }

  private async finish(reason: string): Promise<void> {
    const { server, clock } = this.options
    const endedAtMs = this.speechStartedAtMs + millisecondsOfSamples(this.audio.byteLength / 2)
    try {
      const utteranceId = await this.created
      await this.uploader.finish()
      if (this.over) return
      await server.stop(utteranceId, Math.round(endedAtMs), reason)
    } catch (error) {
      // 409: the server ended it first. Its last words still come.
      if (!(error instanceof VoiceServerRefusal && error.status === 409)) {
        this.end(messageOf(error))
        return
      }
    }
    clock.after(LAST_WORDS_WAIT_MS, () => this.end('The voice server never said it was done, so some words may be missing.'))
  }

  /** Read the events until the server is done. A dropped stream is opened
   *  again: the server sends everything from the start, and what was already
   *  passed on is not passed on twice. */
  private async followEvents(utteranceId: string): Promise<void> {
    const { server, clock } = this.options
    for (let failures = 0; !this.over;) {
      try {
        for await (const event of server.events(utteranceId, this.eventsAborter.signal)) {
          failures = 0
          this.take(event)
          if (this.over) return
        }
        // The server closes the stream when the utterance is over, and also
        // after five minutes whatever is going on.
        if (this.stopping) {
          this.end(null)
          return
        }
        failures++
      } catch (error) {
        if (this.over) return
        failures++
        if (error instanceof VoiceServerRefusal || failures >= EVENTS_TRIES) {
          this.end(messageOf(error))
          return
        }
      }
      if (failures >= EVENTS_TRIES) {
        this.end('The voice server keeps closing the stream of words.')
        return
      }
      await waitOn(clock, EVENTS_RETRY_WAIT_MS)
    }
  }

  private take(event: UtteranceEvent): void {
    const { listener } = this.options
    switch (event.type) {
      case 'hearing':
        listener.hearing(event.speech)
        return
      case 'partial_transcript':
        if (!this.finishedIndexes.has(event.index)) listener.partialTranscript(event.index, event.text)
        return
      case 'transcript':
        if (this.finishedIndexes.has(event.index)) return
        this.finishedIndexes.add(event.index)
        listener.transcript(event.index, event.text)
        return
      case 'stop_recording':
        if (!this.stopping) listener.stopRequested(event.reason)
        return
      case 'error':
        listener.problem(event.message)
        return
      case 'done':
        this.end(null)
    }
  }

  private end(problem: string | null): void {
    if (this.over) return
    this.over = true
    this.uploader.abandon()
    this.eventsAborter.abort()
    this.options.listener.ended(problem)
  }
}

export function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}
