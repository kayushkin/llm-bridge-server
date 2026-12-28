import { useCallback, useSyncExternalStore } from 'react'
import { readVoiceSettings, VOICE_SETTINGS_KEY, type VoiceSettings } from './voiceSettings'

// Every component that reads the settings sees a save at once, and so does
// another tab of the same browser, through the storage event.

const listeners = new Set<() => void>()
let cachedRaw: string | null | undefined
let cached: ReturnType<typeof readVoiceSettings> | undefined

function snapshot(): ReturnType<typeof readVoiceSettings> {
  const raw = localStorage.getItem(VOICE_SETTINGS_KEY)
  if (cached === undefined || raw !== cachedRaw) {
    cachedRaw = raw
    cached = readVoiceSettings(raw)
  }
  return cached
}

/** Drawn outside a browser there is nothing kept, so the defaults stand. */
const nothingKept = readVoiceSettings(null)

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  const onStorage = (event: StorageEvent) => { if (event.key === VOICE_SETTINGS_KEY) listener() }
  window.addEventListener('storage', onStorage)
  return () => {
    listeners.delete(listener)
    window.removeEventListener('storage', onStorage)
  }
}

export function useVoiceSettings() {
  const { settings, problem } = useSyncExternalStore(subscribe, snapshot, () => nothingKept)
  const save = useCallback((next: VoiceSettings) => {
    localStorage.setItem(VOICE_SETTINGS_KEY, JSON.stringify(next))
    for (const listener of [...listeners]) listener()
  }, [])
  return { settings, problem, save }
}
