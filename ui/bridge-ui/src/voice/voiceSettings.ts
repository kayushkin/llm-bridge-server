/** How Talk reads replies aloud, kept in this browser: the voices are the
 *  device's own, so another device could not use the choice. */
export interface VoiceSettings {
  /** Off, Talk still listens and sends; the replies are only written. */
  readAloud: boolean
  /** The chosen voice's `voiceURI`, or null for the browser's own choice. */
  voiceUri: string | null
  /** 1 is the voice's ordinary speed. */
  rate: number
}

export const VOICE_SETTINGS_KEY = 'chat:voice'
export const DEFAULT_VOICE_SETTINGS: VoiceSettings = { readAloud: true, voiceUri: null, rate: 1 }
export const SLOWEST_RATE = 0.6
export const FASTEST_RATE = 2

/** What the browser has saved. A record that cannot be read is said to be so,
 *  and the defaults stand until the person saves again. */
export function readVoiceSettings(raw: string | null): { settings: VoiceSettings; problem: string | null } {
  if (raw === null) return { settings: DEFAULT_VOICE_SETTINGS, problem: null }
  let saved: unknown
  try {
    saved = JSON.parse(raw)
  } catch {
    saved = null
  }
  const record = typeof saved === 'object' && saved !== null ? saved as Partial<Record<keyof VoiceSettings, unknown>> : {}
  const { readAloud, voiceUri, rate } = record
  if (
    typeof readAloud !== 'boolean' ||
    (voiceUri !== null && typeof voiceUri !== 'string') ||
    typeof rate !== 'number' || !(rate >= SLOWEST_RATE && rate <= FASTEST_RATE)
  ) {
    return { settings: DEFAULT_VOICE_SETTINGS, problem: 'The voice settings saved in this browser could not be read, so the defaults apply. Save them again to replace them.' }
  }
  return { settings: { readAloud, voiceUri, rate }, problem: null }
}

/** The voices to offer: the person's own languages first, then the rest, each
 *  group by name. */
export function voicesInOrder<Voice extends { name: string; lang: string }>(voices: readonly Voice[], languages: readonly string[]): Voice[] {
  // Android writes en_US where others write en-US.
  const languageOf = (tag: string) => tag.toLowerCase().replaceAll('_', '-')
  const spoken = languages.map((language) => languageOf(language).split('-')[0])
  const place = (voice: Voice) => {
    const index = spoken.indexOf(languageOf(voice.lang).split('-')[0])
    return index === -1 ? spoken.length : index
  }
  return [...voices].sort((first, second) => place(first) - place(second) || languageOf(first.lang).localeCompare(languageOf(second.lang)) || first.name.localeCompare(second.name))
}
