import { VOICE_SAMPLE_RATE } from './pcmResampler'

const BYTES_PER_SAMPLE = 2

export function bytesOfMilliseconds(milliseconds: number): number {
  return Math.round((milliseconds * VOICE_SAMPLE_RATE) / 1000) * BYTES_PER_SAMPLE
}

export function millisecondsOfSamples(samples: number): number {
  return (samples * 1000) / VOICE_SAMPLE_RATE
}

/** Everything recorded for one utterance, read by byte offset. All of it is
 *  kept until the utterance ends, because the server may ask to go on from an
 *  earlier byte: a minute is about 2 MB. */
export class RecordedAudio {
  private readonly pieces: Array<{ startsAtByte: number; bytes: Uint8Array }> = []
  private length = 0

  get byteLength(): number {
    return this.length
  }

  add(samples: Int16Array): void {
    if (samples.length === 0) return
    const bytes = new Uint8Array(samples.length * BYTES_PER_SAMPLE)
    const view = new DataView(bytes.buffer)
    // The server reads the low byte first, whatever this machine does.
    for (let index = 0; index < samples.length; index++) view.setInt16(index * BYTES_PER_SAMPLE, samples[index]!, true)
    this.pieces.push({ startsAtByte: this.length, bytes })
    this.length += bytes.length
  }

  /** Up to `maximumBytes` from `offset` on. Both are even, so no 16-bit sample
   *  is ever cut in two. */
  read(offset: number, maximumBytes: number): Uint8Array<ArrayBuffer> {
    const end = Math.min(this.length, offset + maximumBytes)
    const result = new Uint8Array(Math.max(0, end - offset))
    if (result.length === 0) return result
    let index = this.pieceHolding(offset)
    for (let position = offset; position < end; index++) {
      const piece = this.pieces[index]!
      const from = position - piece.startsAtByte
      const to = Math.min(piece.bytes.length, end - piece.startsAtByte)
      result.set(piece.bytes.subarray(from, to), position - offset)
      position += to - from
    }
    return result
  }

  private pieceHolding(offset: number): number {
    let low = 0
    let high = this.pieces.length - 1
    while (low < high) {
      const middle = Math.ceil((low + high) / 2)
      if (this.pieces[middle]!.startsAtByte <= offset) low = middle
      else high = middle - 1
    }
    return low
  }
}

/** The last moments the microphone heard, kept while no utterance is open. An
 *  utterance starts with them, because the sound that opened it is already
 *  past by the time anything has noticed it. */
export class RecentAudio {
  private pieces: Int16Array[] = []
  private samples = 0

  private readonly keptMilliseconds: number

  constructor(keptMilliseconds: number) {
    this.keptMilliseconds = keptMilliseconds
  }

  add(samples: Int16Array): void {
    this.pieces.push(samples)
    this.samples += samples.length
    while (this.pieces.length > 1 && millisecondsOfSamples(this.samples - this.pieces[0]!.length) >= this.keptMilliseconds) {
      this.samples -= this.pieces.shift()!.length
    }
  }

  /** The newest `milliseconds` of it as one piece, and nothing is kept after. */
  take(milliseconds: number = this.keptMilliseconds): Int16Array {
    const wanted = Math.min(this.samples, Math.round((milliseconds * VOICE_SAMPLE_RATE) / 1000))
    const all = new Int16Array(this.samples)
    let position = 0
    for (const piece of this.pieces) {
      all.set(piece, position)
      position += piece.length
    }
    this.clear()
    return all.slice(all.length - wanted)
  }

  clear(): void {
    this.pieces = []
    this.samples = 0
  }
}
