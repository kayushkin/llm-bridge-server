/** Time as the voice code reads it, so a test can hold it still and move it. */
export interface VoiceClock {
  now(): number
  /** Runs `action` once after `milliseconds`; the answer cancels it. */
  after(milliseconds: number, action: () => void): () => void
}

export const browserClock: VoiceClock = {
  now: () => Date.now(),
  after: (milliseconds, action) => {
    const timer = setTimeout(action, milliseconds)
    return () => clearTimeout(timer)
  },
}

export function waitOn(clock: VoiceClock, milliseconds: number): Promise<void> {
  return new Promise((resolve) => { clock.after(milliseconds, resolve) })
}
