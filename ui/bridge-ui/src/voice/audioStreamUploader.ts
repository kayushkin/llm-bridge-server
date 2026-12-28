import { bytesOfMilliseconds, type RecordedAudio } from './recordedAudio'
import { waitOn, type VoiceClock } from './voiceClock'

/** What the server says to one piece of sound. */
export type AudioChunkAnswer =
  | { kind: 'received'; receivedBytes: number }
  /** It is not at the byte we sent; it wants to go on from this one. */
  | { kind: 'wrong_offset'; expectedOffsetBytes: number }
  /** It has stopped listening to this utterance: send nothing more. */
  | { kind: 'stopped' }

/** A refusal that sending again cannot mend. Anything else thrown while
 *  sending is taken as a fault of the network and tried again. */
export class VoiceServerRefusal extends Error {
  readonly status: number

  constructor(message: string, status: number) {
    super(message)
    this.status = status
    this.name = 'VoiceServerRefusal'
  }
}

/** The least sound worth a request, except at the end. The server can act only
 *  on what has arrived, so this is added to the wait after the last word. One
 *  request is in flight at a time, so on a slow line the next carries more. */
const SMALLEST_CHUNK_BYTES = bytesOfMilliseconds(100)
/** The server takes at most 60 s in one request. */
const LARGEST_CHUNK_BYTES = bytesOfMilliseconds(30_000)
const FIRST_RETRY_WAIT_MS = 250
const LONGEST_RETRY_WAIT_MS = 4_000
/** The server ends a stream after 20 s without sound, so trying longer than
 *  that only hides that the words are lost. */
const GIVE_UP_AFTER_MS = 20_000

export interface AudioStreamUploaderOptions {
  audio: RecordedAudio
  sendChunk: (offsetBytes: number, chunk: Uint8Array<ArrayBuffer>) => Promise<AudioChunkAnswer>
  clock: VoiceClock
}

/** Sends one utterance's sound in order: one request at a time, each from the
 *  byte the server says it has reached. */
export class AudioStreamUploader {
  private readonly options: AudioStreamUploaderOptions
  private sentBytes = 0
  private sending = false
  private finishing = false
  private ended = false
  private firstFailureAtMs: number | null = null
  private retryWaitMs = FIRST_RETRY_WAIT_MS
  private readonly allSent: Promise<void>
  private resolveAllSent!: () => void
  private rejectAllSent!: (error: unknown) => void

  constructor(options: AudioStreamUploaderOptions) {
    this.options = options
    this.allSent = new Promise((resolve, reject) => {
      this.resolveAllSent = resolve
      this.rejectAllSent = reject
    })
    // Whoever calls `finish` sees the failure; until then nobody listens.
    this.allSent.catch(() => {})
  }

  /** Call after each addition to the recording. */
  audioAdded(): void {
    void this.sendWaitingAudio()
  }

  /** Send what is left, however little, and answer once the server has it all
   *  or has said it wants no more. */
  finish(): Promise<void> {
    this.finishing = true
    void this.sendWaitingAudio()
    return this.allSent
  }

  /** Send nothing more, and let whoever waits go on. */
  abandon(): void {
    this.end()
  }

  /** Answers with the failure that ended the sending, and never if none did. */
  whenFailed(listener: (error: unknown) => void): void {
    this.allSent.catch(listener)
  }

  private get waitingBytes(): number {
    return this.options.audio.byteLength - this.sentBytes
  }

  private async sendWaitingAudio(): Promise<void> {
    if (this.sending || this.ended) return
    this.sending = true
    try {
      while (!this.ended && this.waitingBytes >= (this.finishing ? 1 : SMALLEST_CHUNK_BYTES)) {
        await this.sendOneChunk()
      }
      if (this.finishing && !this.ended) this.end()
    } catch (error) {
      this.ended = true
      this.rejectAllSent(error)
    } finally {
      this.sending = false
    }
  }

  private async sendOneChunk(): Promise<void> {
    const offset = this.sentBytes
    try {
      const answer = await this.options.sendChunk(offset, this.options.audio.read(offset, LARGEST_CHUNK_BYTES))
      if (answer.kind === 'stopped') {
        this.end()
        return
      }
      const reached = answer.kind === 'received' ? answer.receivedBytes : answer.expectedOffsetBytes
      if (reached % 2 !== 0 || reached < 0 || reached > this.options.audio.byteLength) {
        throw new VoiceServerRefusal(`the voice server says it has ${reached} bytes of ${this.options.audio.byteLength}`, 409)
      }
      // An answer that moves nothing would send the same bytes for ever.
      if (reached === offset) throw new Error('the voice server did not take the sound')
      this.sentBytes = reached
      this.firstFailureAtMs = null
      this.retryWaitMs = FIRST_RETRY_WAIT_MS
    } catch (error) {
      if (error instanceof VoiceServerRefusal) throw error
      const now = this.options.clock.now()
      this.firstFailureAtMs ??= now
      if (now - this.firstFailureAtMs >= GIVE_UP_AFTER_MS) throw error
      await waitOn(this.options.clock, this.retryWaitMs)
      this.retryWaitMs = Math.min(LONGEST_RETRY_WAIT_MS, this.retryWaitMs * 2)
    }
  }

  private end(): void {
    this.ended = true
    this.resolveAllSent()
  }
}
