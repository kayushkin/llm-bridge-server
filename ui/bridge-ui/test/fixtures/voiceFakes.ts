import type { MicrophoneListener, OpenMicrophone } from '../../src/voice/microphone'
import type { SpeechOutput, SpokenPieceListener } from '../../src/voice/speechOutput'
import type { VoiceClock } from '../../src/voice/voiceClock'
import type { NewUtterance, UtteranceEvent } from '../../src/voice/voiceIntakeClient'
import type { VoiceServer } from '../../src/voice/voiceUtterance'
import type { AudioChunkAnswer } from '../../src/voice/audioStreamUploader'

/** Lets every promise that can go on do so. */
export async function settled(): Promise<void> {
  for (let round = 0; round < 40; round++) await Promise.resolve()
}

export class FakeClock implements VoiceClock {
  private time = 1_000_000
  private timers: Array<{ at: number; action: () => void }> = []

  now(): number {
    return this.time
  }

  after(milliseconds: number, action: () => void): () => void {
    const timer = { at: this.time + milliseconds, action }
    this.timers.push(timer)
    return () => { this.timers = this.timers.filter((each) => each !== timer) }
  }

  async pass(milliseconds: number): Promise<void> {
    const until = this.time + milliseconds
    await settled()
    for (;;) {
      const next = this.timers.filter((timer) => timer.at <= until).sort((first, second) => first.at - second.at)[0]
      if (!next) break
      this.timers = this.timers.filter((timer) => timer !== next)
      this.time = next.at
      next.action()
      await settled()
    }
    this.time = until
  }
}

/** One utterance as the fake server holds it. The test says what it hears. */
export class FakeUtterance {
  readonly made: NewUtterance
  bytes = new Uint8Array(0)
  stoppedBecause: string | null = null
  endedAtMs: number | null = null
  canceled = false
  eventsAskedFor = 0
  private readonly history: UtteranceEvent[] = []
  private wake: Array<() => void> = []

  constructor(made: NewUtterance) {
    this.made = made
  }

  tell(event: UtteranceEvent): void {
    this.history.push(event)
    for (const wake of this.wake.splice(0)) wake()
  }

  async *events(signal: AbortSignal): AsyncGenerator<UtteranceEvent> {
    this.eventsAskedFor++
    for (let next = 0; ;) {
      while (next < this.history.length) {
        const event = this.history[next++]!
        yield event
        if (event.type === 'done') return
      }
      await new Promise<void>((resolve) => {
        this.wake.push(resolve)
        signal.addEventListener('abort', () => resolve(), { once: true })
      })
      if (signal.aborted) return
    }
  }
}

export class FakeVoiceServer implements VoiceServer {
  readonly utterances: FakeUtterance[] = []
  /** What was asked, in order. */
  readonly calls: string[] = []
  /** Set to refuse or delay the next create. */
  beforeCreate: () => Promise<void> = async () => {}
  answerChunk: (utterance: FakeUtterance, offset: number, chunk: Uint8Array) => AudioChunkAnswer | Promise<AudioChunkAnswer> =
    (utterance, offset, chunk) => {
      if (utterance.stoppedBecause !== null) return { kind: 'stopped' }
      if (offset > utterance.bytes.length) return { kind: 'wrong_offset', expectedOffsetBytes: utterance.bytes.length }
      const grown = new Uint8Array(offset + chunk.length)
      grown.set(utterance.bytes.subarray(0, offset))
      grown.set(chunk, offset)
      utterance.bytes = grown
      return { kind: 'received', receivedBytes: grown.length }
    }

  get newest(): FakeUtterance {
    return this.utterances[this.utterances.length - 1]!
  }

  async createUtterance(made: NewUtterance): Promise<string> {
    this.calls.push('create')
    await this.beforeCreate()
    this.utterances.push(new FakeUtterance(made))
    return `utterance_${this.utterances.length - 1}`
  }

  async sendAudio(id: string, offset: number, chunk: Uint8Array<ArrayBuffer>): Promise<AudioChunkAnswer> {
    this.calls.push(`audio ${offset}`)
    return this.answerChunk(this.held(id), offset, chunk)
  }

  async stop(id: string, endedAtMs: number, reason: string): Promise<void> {
    this.calls.push(`stop ${reason}`)
    this.held(id).stoppedBecause = reason
    this.held(id).endedAtMs = endedAtMs
  }

  async cancel(id: string): Promise<void> {
    this.calls.push('cancel')
    this.held(id).canceled = true
  }

  events(id: string, signal: AbortSignal): AsyncGenerator<UtteranceEvent> {
    this.calls.push('events')
    return this.held(id).events(signal)
  }

  private held(id: string): FakeUtterance {
    return this.utterances[Number(id.replace('utterance_', ''))]!
  }
}

/** A microphone the test speaks into. */
export class FakeMicrophone {
  private readonly clock: FakeClock
  listener: MicrophoneListener | null = null
  timesOpened = 0
  isOpen = false

  constructor(clock: FakeClock) {
    this.clock = clock
  }

  readonly open: OpenMicrophone = async (listener) => {
    this.timesOpened++
    this.isOpen = true
    this.listener = listener
    return { close: () => { this.isOpen = false } }
  }

  /** Sound of one loudness (0 to 1), in the 20 ms pieces the browser gives. */
  async hear(loudness: number, milliseconds: number): Promise<void> {
    for (let heard = 0; heard < milliseconds; heard += 20) {
      if (this.isOpen) this.listener!.sound(soundOf(loudness, 20))
      await this.clock.pass(20)
    }
  }
}

export function soundOf(loudness: number, milliseconds: number): Int16Array {
  const samples = new Int16Array(milliseconds * 16)
  // A square wave: its loudness is its height.
  for (let index = 0; index < samples.length; index++) samples[index] = Math.round((index % 2 === 0 ? 1 : -1) * loudness * 32_767)
  return samples
}

/** A voice that reads when the test says so. */
export class FakeSpeech implements SpeechOutput {
  readonly said: string[] = []
  stops = 0
  private given: Array<{ text: string; listener: SpokenPieceListener }> = []

  /** The sentence being read, or null in silence. */
  get reading(): string | null {
    return this.given[0]?.text ?? null
  }

  say(text: string, listener: SpokenPieceListener): void {
    this.given.push({ text, listener })
    if (this.given.length === 1) this.begin()
  }

  stop(): void {
    this.stops++
    this.given = []
  }

  unlock(): void {}

  unavailable(): string | null {
    return null
  }

  finishSentence(): void {
    const over = this.given.shift()!
    if (this.given.length > 0) this.begin()
    over.listener.finished()
  }

  private begin(): void {
    this.said.push(this.given[0]!.text)
    this.given[0]!.listener.started()
  }
}
