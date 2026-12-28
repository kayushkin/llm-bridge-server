import { describe, expect, it } from 'vitest'
import { PcmResampler } from '../src/voice/pcmResampler'

function tone(frequency: number, rate: number, seconds: number): Float32Array {
  return Float32Array.from({ length: Math.round(rate * seconds) }, (_, index) => 0.5 * Math.sin((2 * Math.PI * frequency * index) / rate))
}

/** Runs it through in 20 ms pieces, as the microphone gives it. */
function resampled(input: Float32Array, rate: number): Int16Array {
  const resampler = new PcmResampler(rate)
  const pieces: number[] = []
  const pieceLength = Math.round(rate / 50)
  for (let start = 0; start < input.length; start += pieceLength) {
    pieces.push(...resampler.push(input.subarray(start, start + pieceLength)))
  }
  pieces.push(...resampler.flush())
  return Int16Array.from(pieces)
}

function loudness(samples: Int16Array): number {
  const middle = samples.subarray(800, samples.length - 800)
  return Math.sqrt(middle.reduce((sum, sample) => sum + (sample / 32_767) ** 2, 0) / middle.length)
}

describe('PcmResampler', () => {
  it.each([48_000, 44_100, 96_000, 32_000, 16_000, 8_000])('gives 16,000 samples a second from %i', (rate) => {
    const output = resampled(tone(440, rate, 1), rate)
    expect(Math.abs(output.length - 16_000)).toBeLessThanOrEqual(2)
  })

  it.each([48_000, 44_100])('keeps a voice as it was at %i', (rate) => {
    const output = resampled(tone(1_000, rate, 1), rate)
    // Beside a tone made at 16 kHz, a sample or a phase out of place shows.
    let worst = 0
    for (let index = 200; index < 15_800; index++) {
      worst = Math.max(worst, Math.abs(output[index]! / 32_767 - 0.5 * Math.sin((2 * Math.PI * 1_000 * index) / 16_000)))
    }
    expect(worst).toBeLessThan(0.003)
  })

  it('takes out what 16 kHz cannot carry instead of folding it into the voice', () => {
    // 11 kHz would come back as a 5 kHz whistle if every third sample were taken.
    expect(loudness(resampled(tone(11_000, 48_000, 1), 48_000))).toBeLessThan(0.0005)
    expect(loudness(resampled(tone(6_000, 48_000, 1), 48_000))).toBeGreaterThan(0.33)
  })

  it('gives the same sound whatever the pieces are', () => {
    const input = tone(700, 44_100, 0.5)
    const inOne = new PcmResampler(44_100)
    const whole = [...inOne.push(input), ...inOne.flush()]
    const inMany = new PcmResampler(44_100)
    const pieces: number[] = []
    for (let start = 0, size = 1; start < input.length; start += size, size = (size * 7) % 311 + 1) {
      pieces.push(...inMany.push(input.subarray(start, start + size)))
    }
    pieces.push(...inMany.flush())
    expect(pieces).toEqual(whole)
  })

  it('clips a sample that is too loud instead of wrapping it round', () => {
    expect([...new PcmResampler(16_000).push(Float32Array.from([2, -2, 0]))]).toEqual([32_767, -32_767, 0])
  })
})
