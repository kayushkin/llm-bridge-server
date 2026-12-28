import { millisecondsOfSamples } from './recordedAudio'

/** How loud a piece of sound is: its root mean square, 0 to 1. */
export function loudnessOf(samples: Int16Array): number {
  if (samples.length === 0) return 0
  let sum = 0
  for (const sample of samples) sum += (sample / 32_768) ** 2
  return Math.sqrt(sum / samples.length)
}

const QUIETEST_SHOWN_DECIBELS = -55
const LOUDEST_SHOWN_DECIBELS = -14

/** Where a loudness sits on the meter, 0 to 1. Ears hear ratios, so the meter
 *  is in decibels: a plain loudness would leave ordinary speech at the bottom. */
export function meterLevelOf(loudness: number): number {
  if (loudness <= 0) return 0
  const decibels = 20 * Math.log10(loudness)
  const level = (decibels - QUIETEST_SHOWN_DECIBELS) / (LOUDEST_SHOWN_DECIBELS - QUIETEST_SHOWN_DECIBELS)
  return Math.max(0, Math.min(1, level))
}

/** The quietest a voice is taken to be, whatever the room. */
const QUIETEST_VOICE = 0.006
/** How far above the room's own noise a voice must stand. */
const VOICE_OVER_ROOM = 3
/** How long it must stay there, so a click or a key is not a voice. */
const VOICE_LASTS_MS = 60

/** The noise of the room, learned while nobody speaks: down at once, up slowly,
 *  so a sentence does not teach it that the room is loud. */
export class RoomNoise {
  private learned: number | null = null

  get level(): number {
    return this.learned ?? 0
  }

  hear(loudness: number, milliseconds: number): void {
    if (this.learned === null) this.learned = Math.min(loudness, QUIETEST_VOICE)
    else if (loudness < this.learned) this.learned += (loudness - this.learned) * 0.3
    // Doubles in about five seconds of steady sound, a fan that came on.
    else this.learned = Math.min(loudness, Math.max(this.learned, 0.0005) * 2 ** (milliseconds / 5_000))
  }
}

/** Says when somebody begins to speak, while no utterance is open. The server
 *  judges what is speech; this only decides when to ask it, so it leans
 *  towards asking. */
export class VoiceOnsetDetector {
  private loudForMs = 0

  private readonly room: RoomNoise

  constructor(room: RoomNoise) {
    this.room = room
  }

  /** True once, when a voice has lasted long enough. */
  hear(samples: Int16Array): boolean {
    const loudness = loudnessOf(samples)
    const milliseconds = millisecondsOfSamples(samples.length)
    const loud = loudness > Math.max(QUIETEST_VOICE, this.room.level * VOICE_OVER_ROOM)
    this.room.hear(loudness, milliseconds)
    this.loudForMs = loud ? this.loudForMs + milliseconds : 0
    if (this.loudForMs < VOICE_LASTS_MS) return false
    this.loudForMs = 0
    return true
  }

  reset(): void {
    this.loudForMs = 0
  }
}

/** How much louder than its own voice a person must be to stop the reading. */
const PERSON_OVER_ECHO = 1.8
/** Stop at once, but not for a knock on the desk. */
const INTERRUPTION_LASTS_MS = 120
/** A gap this short inside a word does not start the count again. */
const GAP_WITHIN_A_WORD_MS = 60
/** At first there is nothing learned about how much of the reading voice comes
 *  back through the microphone, so for this long every sound is a lesson and
 *  only a very loud one is a person. */
const LEARNING_MS = 400
const LOUD_WHATEVER_WAS_LEARNED = 0.12
/** Half of what was learned is forgotten in this long, so one loud word early
 *  on does not make the reading deaf to the person for the rest of it. */
const ECHO_HALF_LIFE_MS = 6_000

/** Hears a person speaking over the reading voice.
 *
 *  The browser takes most of its own voice out of what the microphone hears.
 *  What is left differs from machine to machine, from nothing with headphones
 *  to clearly audible on a laptop whose browser cannot cancel the system's
 *  voices. So this learns how loud the remainder is and answers only to
 *  something well above it, which on a machine with good cancelling is any
 *  ordinary voice. */
export class InterruptionDetector {
  private echo = 0
  private speakingForMs = 0
  private loudForMs = 0
  private quietForMs = 0

  private readonly room: RoomNoise

  constructor(room: RoomNoise) {
    this.room = room
  }

  /** The reading voice begins, after a silence. What was learned of its echo is
   *  kept, since the room and the speakers are the same. */
  readingStarted(): void {
    this.speakingForMs = 0
    this.loudForMs = 0
    this.quietForMs = 0
  }

  /** Something it took for a person turned out to be its own voice. */
  wasOnlyEcho(loudness: number): void {
    this.echo = Math.max(this.echo, loudness)
  }

  /** True when somebody is speaking over the reading. */
  hear(samples: Int16Array): boolean {
    const loudness = loudnessOf(samples)
    const milliseconds = millisecondsOfSamples(samples.length)
    this.speakingForMs += milliseconds
    this.echo *= 0.5 ** (milliseconds / ECHO_HALF_LIFE_MS)
    const learning = this.speakingForMs <= LEARNING_MS
    const threshold = Math.max(
      QUIETEST_VOICE * 2,
      this.room.level * VOICE_OVER_ROOM,
      this.echo * PERSON_OVER_ECHO,
      learning ? LOUD_WHATEVER_WAS_LEARNED : 0,
    )
    if (loudness <= threshold) {
      this.echo = Math.max(this.echo, loudness)
      this.quietForMs += milliseconds
      if (this.quietForMs > GAP_WITHIN_A_WORD_MS) this.loudForMs = 0
      return false
    }
    this.quietForMs = 0
    this.loudForMs += milliseconds
    return this.loudForMs >= INTERRUPTION_LASTS_MS
  }
}
