import { afterEach, describe, expect, it, vi } from 'vitest'
import { microphoneProblemOf, openBrowserMicrophone } from '../src/voice/microphone'
import { InterruptionDetector, loudnessOf, meterLevelOf, RoomNoise, VoiceOnsetDetector } from '../src/voice/soundLevel'
import { BrowserSpeechOutput } from '../src/voice/speechOutput'
import { DEFAULT_VOICE_SETTINGS, readVoiceSettings, voicesInOrder } from '../src/voice/voiceSettings'
import { voiceShortcutOf, voiceShortcutText } from '../src/voice/voiceShortcut'
import { FakeClock } from './fixtures/voiceFakes'

/** 20 ms of a tone whose loudness (root mean square) is `loudness`. */
function tone(loudness: number): Int16Array {
  return Int16Array.from({ length: 320 }, (_, index) => Math.round(Math.sin((index / 320) * Math.PI * 16) * loudness * Math.SQRT2 * 32_767))
}

afterEach(() => vi.unstubAllGlobals())

describe('how loud it is', () => {
  it('measures a tone, and silence', () => {
    expect(loudnessOf(tone(0.1))).toBeCloseTo(0.1, 2)
    expect(loudnessOf(new Int16Array(320))).toBe(0)
    expect(loudnessOf(new Int16Array(0))).toBe(0)
  })

  it('puts silence at the bottom of the meter, speech in the middle and a shout at the top', () => {
    expect(meterLevelOf(0)).toBe(0)
    expect(meterLevelOf(0.0005)).toBe(0)
    expect(meterLevelOf(0.03)).toBeGreaterThan(0.4)
    expect(meterLevelOf(0.03)).toBeLessThan(0.75)
    expect(meterLevelOf(0.6)).toBe(1)
  })
})

describe('noticing that somebody begins to speak', () => {
  it('takes a voice, and not a click or the room’s own noise', () => {
    const room = new RoomNoise()
    const onset = new VoiceOnsetDetector(room)
    for (let piece = 0; piece < 50; piece++) expect(onset.hear(tone(0.004))).toBe(false)
    expect(onset.hear(tone(0.2))).toBe(false)
    for (let piece = 0; piece < 10; piece++) expect(onset.hear(tone(0.004))).toBe(false)
    expect([1, 2, 3, 4, 5].map(() => onset.hear(tone(0.05)))).toContain(true)
  })
})

describe('noticing that somebody speaks over the reading', () => {
  it('learns how loud its own echo is, and takes only what stands well above it', () => {
    const interruption = new InterruptionDetector(new RoomNoise())
    interruption.readingStarted()
    const echo = Array.from({ length: 150 }, (_, piece) => interruption.hear(tone(0.02 + 0.01 * Math.sin(piece))))
    expect(echo).not.toContain(true)
    const person = Array.from({ length: 20 }, () => interruption.hear(tone(0.15)))
    expect(person).toContain(true)
  })

  it('does not take the same echo for a person twice', () => {
    const interruption = new InterruptionDetector(new RoomNoise())
    interruption.readingStarted()
    for (let piece = 0; piece < 100; piece++) interruption.hear(tone(0.004))
    const first = Array.from({ length: 20 }, () => interruption.hear(tone(0.05)))
    expect(first).toContain(true)
    interruption.wasOnlyEcho(0.05)
    interruption.readingStarted()
    const second = Array.from({ length: 20 }, () => interruption.hear(tone(0.05)))
    expect(second).not.toContain(true)
  })
})

describe('what is wrong with the microphone', () => {
  const refused = (name: string) => microphoneProblemOf(Object.assign(new Error('refused'), { name }))

  it('tells a refusal, a missing one and a busy one apart', () => {
    expect(refused('NotAllowedError').problem).toBe('permission_refused')
    expect(refused('NotFoundError').problem).toBe('no_microphone')
    expect(refused('NotReadableError').problem).toBe('microphone_busy')
    expect(refused('TypeError').message).toContain('refused')
    expect(refused('NotAllowedError').message).toContain('Allow it')
  })

  it('says a page opened without https can have none, before asking', async () => {
    vi.stubGlobal('window', { isSecureContext: false })
    await expect(openBrowserMicrophone({ sound: () => {}, lost: () => {} })).rejects.toThrow('https')
  })
})

describe('the keys', () => {
  const key = (change: Partial<KeyboardEvent>) =>
    voiceShortcutOf({ code: 'KeyM', altKey: true, ctrlKey: false, metaKey: false, shiftKey: false, repeat: false, ...change })

  it('are Alt+M and Alt+Shift+M, and never a letter somebody types', () => {
    expect(key({})).toBe('dictate')
    expect(key({ shiftKey: true })).toBe('talk')
    expect(key({ altKey: false })).toBeNull()
    expect(key({ ctrlKey: true })).toBeNull()
    expect(key({ metaKey: true })).toBeNull()
    expect(key({ repeat: true })).toBeNull()
    expect(key({ code: 'KeyN' })).toBeNull()
  })

  it('are written as the reader’s keyboard has them', () => {
    expect(voiceShortcutText('talk', 'MacIntel')).toBe('⌥⇧M')
    expect(voiceShortcutText('dictate', 'Win32')).toBe('Alt+M')
  })
})

describe('the settings for reading aloud', () => {
  it('reads what was saved, and says so when it cannot', () => {
    expect(readVoiceSettings(null)).toEqual({ settings: DEFAULT_VOICE_SETTINGS, problem: null })
    const saved = { readAloud: false, voiceUri: 'voice:one', rate: 1.4 }
    expect(readVoiceSettings(JSON.stringify(saved))).toEqual({ settings: saved, problem: null })
    for (const broken of ['{', '{"rate":1}', '{"readAloud":true,"voiceUri":null,"rate":9}', 'null']) {
      const { settings, problem } = readVoiceSettings(broken)
      expect(settings).toEqual(DEFAULT_VOICE_SETTINGS)
      expect(problem).toContain('could not be read')
    }
  })

  it('offers the voices of the person’s own languages first', () => {
    const voices = [
      { name: 'Anna', lang: 'de-DE' }, { name: 'Zoe', lang: 'en_US' }, { name: 'Amy', lang: 'en-US' }, { name: 'Luc', lang: 'fr-FR' },
    ]
    expect(voicesInOrder(voices, ['fr-CA', 'en']).map((voice) => voice.name)).toEqual(['Luc', 'Amy', 'Zoe', 'Anna'])
  })
})

describe('the browser’s own voice', () => {
  /** A speechSynthesis that speaks when the test says so. */
  function fakeBrowserSpeech() {
    const spoken: SpeechSynthesisUtterance[] = []
    let canceled = 0
    vi.stubGlobal('SpeechSynthesisUtterance', class { text: string; constructor(text: string) { this.text = text } })
    vi.stubGlobal('speechSynthesis', {
      speak: (utterance: SpeechSynthesisUtterance) => spoken.push(utterance),
      cancel: () => { canceled++ },
      getVoices: () => [{ voiceURI: 'voice:one', lang: 'en-US' }],
    })
    return { spoken, canceledTimes: () => canceled }
  }
  const listener = () => {
    const events: string[] = []
    return { events, started: () => events.push('started'), finished: () => events.push('finished'), failed: (why: string) => events.push(why) }
  }

  it('reads one sentence after another, with the voice and speed chosen', () => {
    const { spoken } = fakeBrowserSpeech()
    const speech = new BrowserSpeechOutput(() => ({ voiceUri: 'voice:one', rate: 1.3 }), new FakeClock())
    const first = listener()
    const second = listener()
    speech.say('One.', first)
    speech.say('Two.', second)
    expect(spoken.map((utterance) => utterance.text)).toEqual(['One.'])
    expect(spoken[0].rate).toBe(1.3)
    expect(spoken[0].voice?.voiceURI).toBe('voice:one')
    spoken[0].onstart!({} as SpeechSynthesisEvent)
    spoken[0].onend!({} as SpeechSynthesisEvent)
    expect(first.events).toEqual(['started', 'finished'])
    expect(spoken.map((utterance) => utterance.text)).toEqual(['One.', 'Two.'])
  })

  it('goes on when the browser loses a sentence and never says it ended', async () => {
    const { spoken, canceledTimes } = fakeBrowserSpeech()
    const clock = new FakeClock()
    const speech = new BrowserSpeechOutput(() => ({ voiceUri: null, rate: 1 }), clock)
    const lost = listener()
    speech.say('Lost.', lost)
    speech.say('Next.', listener())
    await clock.pass(10_000)
    expect(lost.events).toEqual(['finished'])
    expect(canceledTimes()).toBeGreaterThan(0)
    expect(spoken.map((utterance) => utterance.text)).toEqual(['Lost.', 'Next.'])
  })

  it('is silent at once when stopped, and says nothing more', () => {
    const { spoken, canceledTimes } = fakeBrowserSpeech()
    const speech = new BrowserSpeechOutput(() => ({ voiceUri: null, rate: 1 }), new FakeClock())
    const stopped = listener()
    speech.say('A long reply.', stopped)
    speech.say('And more.', stopped)
    speech.stop()
    expect(canceledTimes()).toBe(1)
    spoken[0].onend!({} as SpeechSynthesisEvent)
    expect(stopped.events).toEqual([])
    expect(spoken).toHaveLength(1)
  })

  it('says why it cannot read aloud', () => {
    const { spoken } = fakeBrowserSpeech()
    const speech = new BrowserSpeechOutput(() => ({ voiceUri: null, rate: 1 }), new FakeClock())
    const refused = listener()
    speech.say('Hello.', refused)
    spoken[0].onerror!({ error: 'not-allowed' } as SpeechSynthesisErrorEvent)
    expect(refused.events[0]).toContain('press something')
    vi.stubGlobal('speechSynthesis', undefined)
    const none = listener()
    speech.say('Hello.', none)
    expect(none.events[0]).toContain('cannot read aloud')
  })
})
