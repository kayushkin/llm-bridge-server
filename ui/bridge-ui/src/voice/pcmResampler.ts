/** The rate voice-intake takes: 16,000 samples a second, one channel. */
export const VOICE_SAMPLE_RATE = 16_000

/** How many times the filter's sinc crosses zero on each side. More makes the
 *  cut at the top of the kept band sharper and the filter longer; at 24 the
 *  delay from a 48 kHz microphone is about 1.6 ms. */
const ZERO_CROSSINGS = 24
/** The share of the output's band the filter keeps. The rest is the slope down
 *  to where sound would fold back into the voice as a false tone. */
const KEPT_BAND = 0.92
/** The Kaiser window's shape: what must not pass is at least 80 dB down. */
const KAISER_BETA = 8

/** Turns a microphone's samples, in pieces of any length, into 16 kHz 16-bit
 *  samples. A plain average or every third sample would let sound above 8 kHz
 *  fold back into the voice, so each output sample is the input weighed by a
 *  windowed sinc.
 *
 *  Any input rate works: 48,000 is every third sample, 44,100 steps by 441/160,
 *  and the 160 places between input samples an output can fall on each get a
 *  filter of their own, made the first time they are needed. */
export class PcmResampler {
  /** The output falls every `stepNumerator / stepDenominator` input samples. */
  private readonly stepNumerator: number
  private readonly stepDenominator: number
  private readonly halfWidth: number
  private readonly cutoff: number
  private readonly filters = new Map<number, Float32Array>()
  /** Input kept because later outputs still need it. Starts as silence, so the
   *  first output has something to its left. */
  private held: Float32Array
  /** Where the next output falls: a whole sample of `held` and a part of one. */
  private nextIndex: number
  private nextPhase = 0
  private readonly sameRate: boolean

  constructor(inputRate: number, outputRate: number = VOICE_SAMPLE_RATE) {
    if (!Number.isInteger(inputRate) || inputRate <= 0) {
      throw new Error(`a microphone cannot run at ${inputRate} samples a second`)
    }
    const divisor = greatestCommonDivisor(inputRate, outputRate)
    this.stepNumerator = inputRate / divisor
    this.stepDenominator = outputRate / divisor
    this.sameRate = inputRate === outputRate
    this.cutoff = 0.5 * Math.min(1, outputRate / inputRate) * KEPT_BAND
    this.halfWidth = Math.ceil(ZERO_CROSSINGS / (2 * this.cutoff))
    this.held = new Float32Array(this.halfWidth)
    this.nextIndex = this.halfWidth
  }

  /** The output samples this piece completes. The last few milliseconds stay
   *  inside until more input or `flush` arrives. */
  push(input: Float32Array): Int16Array {
    if (this.sameRate) return sixteenBit(input)
    const joined = new Float32Array(this.held.length + input.length)
    joined.set(this.held)
    joined.set(input, this.held.length)
    const output: number[] = []
    // An output needs `halfWidth` input samples on each side of where it falls.
    while (this.nextIndex + this.halfWidth < joined.length) {
      output.push(this.sampleAt(joined, this.nextIndex, this.nextPhase))
      this.nextPhase += this.stepNumerator
      this.nextIndex += Math.floor(this.nextPhase / this.stepDenominator)
      this.nextPhase %= this.stepDenominator
    }
    const firstNeeded = Math.min(joined.length, Math.max(0, this.nextIndex - this.halfWidth + 1))
    this.held = joined.slice(firstNeeded)
    this.nextIndex -= firstNeeded
    return sixteenBit(Float32Array.from(output))
  }

  /** What is still inside once the microphone has closed. */
  flush(): Int16Array {
    return this.sameRate ? new Int16Array(0) : this.push(new Float32Array(this.halfWidth))
  }

  private sampleAt(input: Float32Array, index: number, phase: number): number {
    const filter = this.filterFor(phase)
    const first = index - this.halfWidth + 1
    let sum = 0
    for (let tap = 0; tap < filter.length; tap++) sum += input[first + tap]! * filter[tap]!
    return sum
  }

  private filterFor(phase: number): Float32Array {
    const made = this.filters.get(phase)
    if (made) return made
    const offset = phase / this.stepDenominator
    const filter = new Float32Array(2 * this.halfWidth)
    let total = 0
    for (let tap = 0; tap < filter.length; tap++) {
      const distance = tap - (this.halfWidth - 1) - offset
      const weight = sinc(2 * this.cutoff * distance) * kaiserWindow(distance / this.halfWidth)
      filter[tap] = weight
      total += weight
    }
    // Held to a sum of one, so a steady level comes out as it went in.
    for (let tap = 0; tap < filter.length; tap++) filter[tap]! /= total
    this.filters.set(phase, filter)
    return filter
  }
}

function sixteenBit(samples: Float32Array): Int16Array {
  const result = new Int16Array(samples.length)
  for (let index = 0; index < samples.length; index++) {
    const clipped = Math.max(-1, Math.min(1, samples[index]!))
    result[index] = Math.round(clipped * 32_767)
  }
  return result
}

function greatestCommonDivisor(first: number, second: number): number {
  let [larger, smaller] = [first, second]
  while (smaller !== 0) [larger, smaller] = [smaller, larger % smaller]
  return larger
}

function sinc(value: number): number {
  if (value === 0) return 1
  const angle = Math.PI * value
  return Math.sin(angle) / angle
}

function kaiserWindow(position: number): number {
  if (Math.abs(position) >= 1) return 0
  return besselZero(KAISER_BETA * Math.sqrt(1 - position * position)) / besselZero(KAISER_BETA)
}

/** The modified Bessel function of the first kind, order zero, by its series. */
function besselZero(value: number): number {
  let sum = 1
  let term = 1
  for (let step = 1; term > sum * 1e-10; step++) {
    term *= (value / (2 * step)) ** 2
    sum += term
  }
  return sum
}
