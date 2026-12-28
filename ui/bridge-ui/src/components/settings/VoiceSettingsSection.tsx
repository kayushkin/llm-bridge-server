import { useEffect, useState } from 'react'
import { useBridgeConfig } from '../../context'
import { BrowserSpeechOutput } from '../../voice/speechOutput'
import { useVoiceSettings } from '../../voice/useVoiceSettings'
import { browserClock } from '../../voice/voiceClock'
import { FASTEST_RATE, SLOWEST_RATE, voicesInOrder, type VoiceSettings } from '../../voice/voiceSettings'
import { SettingsSection } from './SettingsSection'

const SAMPLE_SENTENCE = 'This is how I sound when I read a reply to you.'

/** The browser's voices, which most browsers load only after they are asked. */
function useBrowserVoices(): SpeechSynthesisVoice[] {
  const [voices, setVoices] = useState<SpeechSynthesisVoice[]>([])
  useEffect(() => {
    if (typeof speechSynthesis === 'undefined') return
    const read = () => setVoices(speechSynthesis.getVoices())
    read()
    speechSynthesis.addEventListener('voiceschanged', read)
    return () => speechSynthesis.removeEventListener('voiceschanged', read)
  }, [])
  return voices
}

/** How Talk reads replies aloud. A host that gives no voice routes has no Talk,
 *  and does not see this. */
export function VoiceSettingsSection() {
  const { voiceBasePath } = useBridgeConfig()
  const { settings, problem, save } = useVoiceSettings()
  const voices = useBrowserVoices()
  const [sampleProblem, setSampleProblem] = useState<string | null>(null)
  if (voiceBasePath === '') return null

  const change = (part: Partial<VoiceSettings>) => save({ ...settings, ...part })
  const hearIt = () => {
    setSampleProblem(null)
    const sample = new BrowserSpeechOutput(() => settings, browserClock)
    sample.stop()
    sample.say(SAMPLE_SENTENCE, { started: () => {}, finished: () => {}, failed: setSampleProblem })
  }
  const languages = typeof navigator === 'undefined' ? [] : navigator.languages
  const chosenVoiceIsMissing = settings.voiceUri !== null && voices.length > 0 && !voices.some((voice) => voice.voiceURI === settings.voiceUri)

  return (
    <SettingsSection
      id="voice"
      title="Voice"
      scope="browser"
      storedBy="this browser · localStorage"
      help="How Talk, the hands-free mode of a chat, reads replies aloud. The voices are this device’s own, so another browser or phone has others and keeps its own choice."
      status={{ error: problem ?? sampleProblem, note: <span className="bss-help">Saved as you change it.</span> }}
    >
      <div className="bset-field">
        <label className="bset-voice-read-aloud">
          <input type="checkbox" checked={settings.readAloud} onChange={(event) => change({ readAloud: event.target.checked })} />
          Read replies aloud
        </label>
      </div>
      <div className="bset-field">
        <label htmlFor="bset-voice-name">Voice</label>
        <select
          id="bset-voice-name"
          value={settings.voiceUri ?? ''}
          disabled={!settings.readAloud}
          onChange={(event) => change({ voiceUri: event.target.value === '' ? null : event.target.value })}
        >
          <option value="">The browser’s own choice</option>
          {chosenVoiceIsMissing && <option value={settings.voiceUri!}>The voice chosen before, which is not on this device now</option>}
          {voicesInOrder(voices, languages).map((voice) => (
            <option key={voice.voiceURI} value={voice.voiceURI}>{voice.name} · {voice.lang}</option>
          ))}
        </select>
      </div>
      <div className="bset-field">
        <label htmlFor="bset-voice-rate">Speed · {settings.rate.toFixed(1)}×</label>
        <input
          id="bset-voice-rate"
          type="range"
          min={SLOWEST_RATE}
          max={FASTEST_RATE}
          step={0.1}
          value={settings.rate}
          disabled={!settings.readAloud}
          onChange={(event) => change({ rate: Number(event.target.value) })}
        />
      </div>
      <div className="bset-field">
        <button type="button" className="bi-save-btn" disabled={!settings.readAloud} onClick={hearIt}>Hear it</button>
      </div>
    </SettingsSection>
  )
}
