// Sound for Chrome's fake microphone: silence, and pieces shaped like speech.

const RATE = 48_000

/** A 48 kHz mono WAV `seconds` long, with somebody "speaking" in each
 *  `[from, to]`. A hum with syllables in it: noise suppression lets it pass,
 *  where it would take a steady tone out. */
export function wavWithSpeech(seconds, spoken, loudness = 0.35) {
  const samples = new Int16Array(seconds * RATE)
  let phase = 0
  let seed = 7
  const noise = () => ((seed = (seed * 1_103_515_245 + 12_345) & 0x7fffffff) / 0x7fffffff) * 2 - 1
  for (let index = 0; index < samples.length; index++) {
    const time = index / RATE
    let sound = noise() * 0.0008
    if (spoken.some(([from, to]) => time >= from && time < to)) {
      const pitch = 130 + 25 * Math.sin(time * 5.1) + 12 * Math.sin(time * 13)
      phase += (2 * Math.PI * pitch) / RATE
      // Four and a half syllables a second, never quite silent between them.
      const syllable = 0.25 + 0.75 * Math.abs(Math.sin(time * Math.PI * 4.5)) ** 0.7
      const vowel = 500 + 300 * Math.sin(time * 9)
      let voice = 0
      for (let harmonic = 1; harmonic <= 24; harmonic++) {
        const frequency = harmonic * pitch
        const formants = Math.exp(-(((frequency - vowel) / 180) ** 2)) + 0.6 * Math.exp(-(((frequency - 1_500) / 260) ** 2)) + 0.25 * Math.exp(-(((frequency - 2_600) / 300) ** 2))
        voice += (formants + 0.05) * Math.sin(harmonic * phase)
      }
      sound += voice * 0.35 * syllable * loudness + noise() * 0.01
    }
    samples[index] = Math.max(-1, Math.min(1, sound)) * 32_767
  }
  const header = Buffer.alloc(44)
  header.write('RIFF', 0)
  header.writeUInt32LE(36 + samples.byteLength, 4)
  header.write('WAVEfmt ', 8)
  header.writeUInt32LE(16, 16)
  header.writeUInt16LE(1, 20)
  header.writeUInt16LE(1, 22)
  header.writeUInt32LE(RATE, 24)
  header.writeUInt32LE(RATE * 2, 28)
  header.writeUInt16LE(2, 32)
  header.writeUInt16LE(16, 34)
  header.write('data', 36)
  header.writeUInt32LE(samples.byteLength, 40)
  return Buffer.concat([header, Buffer.from(samples.buffer)])
}
