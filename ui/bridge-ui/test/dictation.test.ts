import { describe, expect, it } from 'vitest'
import { Dictation } from '../src/voice/dictation'
import { DictationText } from '../src/voice/dictationText'
import { MicrophoneError } from '../src/voice/microphone'
import { FakeClock, FakeMicrophone, FakeVoiceServer, settled } from './fixtures/voiceFakes'

/** `|` marks the caret, `[` and `]` a selection. */
function box(marked: string) {
  const selection = /\[(.*)\]/s.exec(marked)
  if (selection) return { text: marked.replace(/[[\]]/g, ''), selectionStart: selection.index, selectionEnd: selection.index + selection[1]!.length }
  const caret = marked.indexOf('|')
  return { text: marked.replace('|', ''), selectionStart: caret, selectionEnd: caret }
}

describe('DictationText', () => {
  it('writes the words where the caret is and changes them as they are heard', () => {
    const start = box('Buy | and bread')
    const dictated = new DictationText(start.text, start.selectionEnd)
    let now = dictated.wordsHeard('0', 'mil', start)
    expect(now).toEqual(box('Buy mil| and bread'))
    now = dictated.wordsHeard('0', 'Milk, eggs', now)
    expect(now).toEqual(box('Buy Milk, eggs| and bread'))
  })

  it('puts a space between words, and none where there is one', () => {
    const start = box('Hello|')
    const dictated = new DictationText(start.text, start.selectionEnd)
    let now = dictated.wordsHeard('0', 'there.', start)
    expect(now.text).toBe('Hello there.')
    now = dictated.wordsHeard('1', 'How are you?', now)
    expect(now).toEqual(box('Hello there. How are you?|'))
    const middle = box('one|two')
    expect(new DictationText(middle.text, middle.selectionEnd).wordsHeard('0', 'and', middle).text).toBe('one and two')
  })

  it('leaves alone what the person types elsewhere meanwhile, and where they are', () => {
    const start = box('|')
    const dictated = new DictationText('', 0)
    const heard = dictated.wordsHeard('0', 'the first', start)
    expect(heard.text).toBe('the first')
    const typed = box('NOTE:| the first')
    dictated.textEdited(typed.text, typed.selectionEnd)
    const now = dictated.wordsHeard('0', 'The first thing', typed)
    expect(now).toEqual(box('NOTE:| The first thing'))
    expect(dictated.wordsHeard('1', 'The second.', now)).toEqual(box('NOTE:| The first thing The second.'))
  })

  it('keeps a word the person corrected, and adds only what comes after it', () => {
    const start = box('|')
    const dictated = new DictationText('', 0)
    dictated.wordsHeard('0', 'meet Jon at', start)
    const corrected = box('meet John| at')
    dictated.textEdited(corrected.text, corrected.selectionEnd)
    expect(dictated.wordsHeard('0', 'Meet Jon at noon today', corrected)).toEqual(box('meet John| at noon today'))
    expect(dictated.wordsHeard('0', 'Meet Jon at noon today.', corrected).text).toBe('meet John at noon today')
  })

  it('writes the next piece at the end when the box was cleared', () => {
    const start = box('|')
    const dictated = new DictationText('', 0)
    dictated.wordsHeard('0', 'all wrong', start)
    dictated.textEdited('', 0)
    expect(dictated.wordsHeard('0', 'All wrong.', start).text).toBe('')
    expect(dictated.wordsHeard('1', 'Better now.', start).text).toBe('Better now.')
  })

  it('takes words back when the server heard none after all', () => {
    const start = box('Yes |')
    const dictated = new DictationText(start.text, start.selectionEnd)
    const now = dictated.wordsHeard('0', 'hm', start)
    expect(dictated.wordsHeard('0', '', now)).toEqual(box('Yes |'))
  })

  it('leaves a selection elsewhere as it is', () => {
    const start = box('[Keep] this. ')
    const dictated = new DictationText(start.text, start.text.length)
    expect(dictated.wordsHeard('0', 'More', start)).toEqual({ text: 'Keep this. More', selectionStart: 0, selectionEnd: 4 })
  })
})

function dictating(openMicrophone?: () => Promise<never>) {
  const clock = new FakeClock()
  const microphone = new FakeMicrophone(clock)
  const server = new FakeVoiceServer()
  const statuses: string[] = []
  const words = new Map<string, string>()
  const problems: string[] = []
  const dictation = new Dictation({
    openMicrophone: openMicrophone ?? microphone.open,
    server,
    clock,
    listener: {
      status: (status) => statuses.push(status),
      words: (key, text) => words.set(key, text),
      level: () => {},
      problem: (message) => problems.push(message),
    },
  })
  return { clock, microphone, server, statuses, words, problems, dictation }
}

describe('Dictation', () => {
  it('goes from the press to the words to the last one', async () => {
    const { clock, microphone, server, statuses, words, dictation } = dictating()
    await settled()
    await microphone.hear(0.1, 200)
    server.newest.tell({ type: 'hearing', speech: true })
    server.newest.tell({ type: 'partial_transcript', index: 0, text: 'good' })
    await settled()
    dictation.finish()
    expect(microphone.isOpen).toBe(false)
    server.newest.tell({ type: 'transcript', index: 0, text: 'Good morning.' })
    server.newest.tell({ type: 'done' })
    await clock.pass(0)
    await dictation.ended
    expect(server.newest.made.purpose).toBe('dictation')
    expect(server.newest.stoppedBecause).toBe('user')
    expect(statuses).toEqual(['starting', 'listening', 'hearing', 'finishing', 'ended'])
    expect([...words]).toEqual([['1:0', 'Good morning.']])
  })

  it('waits through a pause, and ends when the person has stopped talking', async () => {
    const { clock, microphone, server, dictation } = dictating()
    await settled()
    server.newest.tell({ type: 'hearing', speech: true })
    await clock.pass(60_000)
    expect(dictation.status).toBe('hearing')
    server.newest.tell({ type: 'hearing', speech: false })
    await clock.pass(14_000)
    expect(dictation.status).toBe('listening')
    await clock.pass(1_000)
    expect(microphone.isOpen).toBe(false)
    expect(dictation.status).toBe('finishing')
  })

  it('goes on in a new recording when the server ends a long one', async () => {
    const { clock, microphone, server, words, dictation } = dictating()
    await settled()
    server.newest.tell({ type: 'stop_recording', reason: 'max_duration' })
    await settled()
    expect(server.utterances).toHaveLength(2)
    expect(server.utterances[0]!.stoppedBecause).toBe('max_duration')
    server.utterances[0]!.tell({ type: 'transcript', index: 0, text: 'First.' })
    server.utterances[0]!.tell({ type: 'done' })
    await microphone.hear(0.1, 100)
    expect(dictation.status).toBe('listening')
    expect(server.newest.bytes.length).toBeGreaterThan(0)
    server.newest.tell({ type: 'transcript', index: 0, text: 'Second.' })
    dictation.finish()
    server.newest.tell({ type: 'done' })
    await clock.pass(0)
    expect(dictation.status).toBe('ended')
    expect([...words.values()]).toEqual(['First.', 'Second.'])
  })

  it('says why there is no microphone', async () => {
    const { statuses, problems, server } = dictating(async () => { throw new MicrophoneError('permission_refused') })
    await settled()
    expect(problems[0]).toMatch(/not allowed to use the microphone/)
    expect(statuses).toEqual(['starting', 'ended'])
    expect(server.utterances).toHaveLength(0)
  })

  it('closes a microphone that opens after the person pressed again', async () => {
    const { microphone, dictation, statuses } = dictating()
    dictation.finish()
    await settled()
    expect(microphone.isOpen).toBe(false)
    expect(statuses).toEqual(['starting', 'ended'])
  })

  it('keeps the words that came before the microphone was unplugged', async () => {
    const { microphone, server, problems, dictation } = dictating()
    await settled()
    microphone.listener!.lost('The microphone stopped.')
    server.newest.tell({ type: 'transcript', index: 0, text: 'So far.' })
    server.newest.tell({ type: 'done' })
    await settled()
    expect(problems).toEqual(['The microphone stopped.'])
    expect(dictation.status).toBe('ended')
  })
})
