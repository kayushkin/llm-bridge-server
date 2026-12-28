import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ChatProvider, useComposer } from '@kayushkin/chat-core'
import Composer from '../src/components/chat/Composer'
import { dictationPlaceholder, TalkStrip, VoiceButtons, VoiceProblem } from '../src/components/chat/VoiceControls'
import type { ComposerVoice } from '../src/components/chat/useComposerVoice'
import { VoiceSettingsSection } from '../src/components/settings/VoiceSettingsSection'
import { BridgeProvider } from '../src/provider'

const asksNothing = (() => { throw new Error('drawing the message box must ask the server nothing') }) as unknown as typeof fetch

function ComposerOfANewChat() {
  return createElement(Composer, {
    sessionId: null, turnRunning: false, waitsForPerson: false, composer: useComposer(null), onFailedAction: () => {},
  })
}

const drawnOnHost = (voiceBasePath: string | undefined, page: () => ReturnType<typeof createElement> | null) =>
  renderToStaticMarkup(
    createElement(BridgeProvider, {
      fetch: asksNothing, basePath: '/api/bridge', voiceBasePath,
      children: createElement(ChatProvider, {
        fetch: asksNothing, basePath: '/api/bridge', cache: false, keepDraftsAndFiltersInBrowser: false,
        children: createElement(page),
      }),
    }))

const quiet: ComposerVoice = {
  available: true, dictation: null, talk: null, heard: '', problem: null, readsAloud: true,
  dismissProblem: () => {}, toggleDictation: () => {}, toggleTalk: () => {}, toggleReadingAloud: () => {},
  finishDictation: async () => true,
}

describe('the message box on a host', () => {
  it('has no microphone where the host names no voice routes', () => {
    const html = drawnOnHost(undefined, ComposerOfANewChat)
    expect(html).toContain('bc-composer-input')
    expect(html).not.toContain('bc-voice')
    expect(drawnOnHost(undefined, VoiceSettingsSection)).toBe('')
  })

  it('has one where it does, between the text and Send, and the settings for reading aloud', () => {
    const html = drawnOnHost('/api/voice', ComposerOfANewChat)
    const places = ['bc-composer-input', 'aria-label="Dictate"', 'aria-label="Talk hands-free"', 'bc-composer-send'].map((part) => html.indexOf(part))
    expect(places).not.toContain(-1)
    expect(places).toEqual([...places].sort((first, second) => first - second))
    expect(html).not.toContain('bc-talk-strip')
    expect(drawnOnHost('/api/voice', VoiceSettingsSection)).toContain('Read replies aloud')
  })
})

describe('the voice buttons', () => {
  const buttons = (change: Partial<ComposerVoice>) =>
    renderToStaticMarkup(createElement(VoiceButtons, { voice: { ...quiet, ...change }, boxIsEmpty: true }))

  it('say what a press does now, and which one is on', () => {
    expect(buttons({})).toContain('aria-label="Dictate"')
    expect(buttons({}).match(/aria-pressed="true"/g)).toBeNull()
    const dictating = buttons({ dictation: 'hearing' })
    expect(dictating).toContain('data-status="hearing"')
    expect(dictating).toContain('aria-label="Stop dictating"')
    expect(dictating.match(/aria-pressed="true"/g)).toHaveLength(1)
    expect(buttons({ talk: 'speaking' })).toContain('aria-label="End the conversation"')
  })

  it('tell a phone whether there is something to send, which takes the Talk button’s place', () => {
    expect(buttons({})).toContain('data-box="empty"')
    expect(renderToStaticMarkup(createElement(VoiceButtons, { voice: quiet, boxIsEmpty: false }))).toContain('data-box="written"')
  })
})

describe('Talk’s strip', () => {
  const strip = (change: Partial<ComposerVoice>) => renderToStaticMarkup(createElement(TalkStrip, { voice: { ...quiet, ...change } }))

  it('is drawn only while Talk is on', () => {
    expect(strip({})).toBe('')
    expect(strip({ talk: 'listening' })).toContain('Listening')
  })

  it('shows the person’s words while they speak and while the reply is awaited, and not over the reply', () => {
    expect(strip({ talk: 'hearing', heard: 'what is the weather' })).toContain('what is the weather')
    expect(strip({ talk: 'thinking', heard: 'what is the weather' })).toContain('what is the weather')
    const speaking = strip({ talk: 'speaking', heard: 'what is the weather' })
    expect(speaking).not.toContain('what is the weather')
    expect(speaking).toContain('Speak to stop.')
  })

  it('has a way to stop the reading alone', () => {
    expect(strip({ talk: 'speaking' })).toMatch(/aria-pressed="true" aria-label="Read replies aloud"/)
    expect(strip({ talk: 'thinking', readsAloud: false })).toMatch(/aria-pressed="false" aria-label="Read replies aloud"/)
  })
})

describe('what the box says', () => {
  it('names what the microphone is doing', () => {
    expect(dictationPlaceholder(null)).toBeNull()
    expect(dictationPlaceholder('starting')).toBe('Opening the microphone…')
    expect(dictationPlaceholder('hearing')).toBe('Listening…')
    expect(dictationPlaceholder('finishing')).toBe('Writing the last words…')
  })

  it('shows a problem until it is dismissed', () => {
    expect(renderToStaticMarkup(createElement(VoiceProblem, { voice: quiet }))).toBe('')
    const html = renderToStaticMarkup(createElement(VoiceProblem, { voice: { ...quiet, problem: 'No microphone was found.' } }))
    expect(html).toContain('role="alert"')
    expect(html).toContain('No microphone was found.')
    expect(html).toContain('aria-label="Dismiss"')
  })
})
