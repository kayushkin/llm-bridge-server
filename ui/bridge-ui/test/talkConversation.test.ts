import { describe, expect, it } from 'vitest'
import type { ReplyMessage } from '../src/voice/replyReader'
import { TalkConversation, type ReplySnapshot } from '../src/voice/talkConversation'
import { FakeClock, FakeMicrophone, FakeSpeech, FakeVoiceServer, settled } from './fixtures/voiceFakes'

const QUIET = 0.001
const VOICE = 0.1
/** What of the reading voice comes back through the microphone. */
const ECHO = 0.03

async function talking(options: { before?: Partial<ReplySnapshot> } = {}) {
  const clock = new FakeClock()
  const microphone = new FakeMicrophone(clock)
  const server = new FakeVoiceServer()
  const speech = new FakeSpeech()
  const statuses: string[] = []
  const sent: string[] = []
  const words: string[] = []
  const problems: string[] = []
  const chat = {
    readsAloud: true,
    send: async (text: string): Promise<string | null> => {
      sent.push(text)
      return null
    },
  }
  const talk = new TalkConversation({
    openMicrophone: microphone.open,
    server,
    clock,
    speech,
    readsAloud: () => chat.readsAloud,
    send: (text) => chat.send(text),
    listener: {
      status: (status) => statuses.push(status),
      words: (text) => words.push(text),
      level: () => {},
      problem: (message) => problems.push(message),
    },
  })
  const reply = (messages: Array<Partial<ReplyMessage> & { id: string; text: string }>, state: Partial<ReplySnapshot> = {}) => {
    talk.replyChanged({
      messages: messages.map((message) => ({ turnId: `turn of ${message.id}`, complete: false, commentary: false, ...message })),
      running: true,
      waitsForPerson: false,
      ...state,
    })
  }
  talk.replyChanged({ messages: [], running: false, waitsForPerson: false, ...options.before })
  await settled()
  /** The person says something, and the server has heard it to its end. */
  const say = async (text: string) => {
    await microphone.hear(VOICE, 300)
    server.newest.tell({ type: 'hearing', speech: true })
    await microphone.hear(VOICE, 300)
    server.newest.tell({ type: 'hearing', speech: false })
    server.newest.tell({ type: 'transcript', index: server.newest.eventsAskedFor * 100 + sent.length, text })
    await settled()
  }
  return { clock, microphone, server, speech, statuses, sent, words, problems, chat, talk, reply, say }
}

describe('TalkConversation', () => {
  it('goes round: hears, sends, reads the reply, listens again', async () => {
    const { clock, microphone, server, speech, statuses, sent, talk, reply, say } = await talking()
    expect(talk.status).toBe('listening')
    await say('How is the weather?')
    expect(sent).toEqual(['How is the weather?'])
    expect(talk.status).toBe('thinking')

    reply([{ id: 'm1', text: 'It is sunny. Take' }])
    expect(speech.reading).toBe('It is sunny.')
    expect(talk.status).toBe('speaking')
    expect(server.utterances[0]!.stoppedBecause).toBe(null)
    await settled()
    expect(server.utterances[0]!.stoppedBecause).toBe('reply_playing')

    reply([{ id: 'm1', text: 'It is sunny. Take a hat.', complete: true }], { running: false })
    speech.finishSentence()
    expect(speech.reading).toBe('Take a hat.')
    speech.finishSentence()
    await clock.pass(1_000)
    expect(statuses).toEqual(['starting', 'listening', 'hearing', 'thinking', 'speaking', 'listening'])
    expect(speech.said).toEqual(['It is sunny.', 'Take a hat.'])
    // The same microphone all along, and a new utterance for the next turn.
    expect(microphone.timesOpened).toBe(1)
    expect(server.utterances).toHaveLength(2)
  })

  it('waits for the last words when "over" gets here before them', async () => {
    const { clock, speech, talk, reply, say } = await talking()
    await say('Which plants want sun?')
    // Nor was anybody told that the turn had begun.
    reply([{ id: 'm1', text: 'Peas want full' }], { running: false })
    await clock.pass(100)
    expect(speech.said).toEqual([])
    reply([{ id: 'm1', text: 'Peas want full sun.' }], { running: false })
    await clock.pass(1_000)
    expect(speech.said).toEqual(['Peas want full sun.'])
    speech.finishSentence()
    expect(talk.status).toBe('listening')
  })

  it('stops reading in the middle of a word when the person speaks, sends their words, and never reads the rest', async () => {
    const { microphone, server, speech, sent, talk, reply } = await talking()
    reply([{ id: 'm1', text: 'One is here. Two is here. Three is here.', complete: true }])
    await microphone.hear(ECHO, 600)
    expect(speech.reading).toBe('One is here.')
    await microphone.hear(VOICE, 140)
    expect(speech.reading).toBe(null)
    expect(talk.status).toBe('hearing')
    // The utterance holds the start of what they said, from before it opened.
    expect(server.newest.bytes.length).toBeGreaterThan(120 * 32)
    server.newest.tell({ type: 'hearing', speech: true })
    server.newest.tell({ type: 'transcript', index: 0, text: 'No, the other one.' })
    await settled()
    expect(sent).toEqual(['No, the other one.'])
    reply([{ id: 'm1', text: 'One is here. Two is here. Three is here. Four.', complete: true }])
    expect(speech.reading).toBe(null)
    reply([{ id: 'm1', text: 'One is here.', complete: true }, { id: 'm2', text: 'The other one. ' }])
    expect(speech.said).toEqual(['One is here.', 'The other one.'])
  })

  it('is not stopped by its own voice, however long it reads', async () => {
    const { microphone, server, speech, reply } = await talking()
    reply([{ id: 'm1', text: 'One long sentence.', complete: true }])
    for (let second = 0; second < 20; second++) {
      await microphone.hear(ECHO, 700)
      await microphone.hear(QUIET, 200)
      await microphone.hear(ECHO * 1.5, 100)
    }
    expect(speech.reading).toBe('One long sentence.')
    // And none of it was sent anywhere.
    expect(server.utterances).toHaveLength(1)
  })

  it('goes on from the same sentence after a cough', async () => {
    const { clock, microphone, speech, sent, talk, reply } = await talking()
    reply([{ id: 'm1', text: 'One is here. Two is here.', complete: true }])
    speech.finishSentence()
    await microphone.hear(ECHO, 600)
    await microphone.hear(VOICE, 140)
    expect(speech.reading).toBe(null)
    await clock.pass(2_500)
    expect(speech.said).toEqual(['One is here.', 'Two is here.', 'Two is here.'])
    expect(talk.status).toBe('speaking')
    expect(sent).toEqual([])
  })

  it('does not send its own words when the server heard those, and is harder to stop after', async () => {
    const { microphone, server, speech, sent, reply } = await talking()
    reply([{ id: 'm1', text: 'The weather in Paris is sunny today. Bye.', complete: true }])
    await microphone.hear(ECHO, 500)
    await microphone.hear(ECHO * 3, 140)
    expect(speech.reading).toBe(null)
    server.newest.tell({ type: 'hearing', speech: true })
    server.newest.tell({ type: 'transcript', index: 0, text: 'weather in Paris is sunny' })
    await settled()
    expect(sent).toEqual([])
    expect(speech.reading).toBe('The weather in Paris is sunny today.')
    await microphone.hear(ECHO * 3, 1_000)
    expect(speech.reading).toBe('The weather in Paris is sunny today.')
  })

  it('waits with a reply that begins while the person is still speaking', async () => {
    const { server, speech, sent, reply, say } = await talking()
    await say('First thought.')
    server.newest.tell({ type: 'hearing', speech: true })
    await settled()
    reply([{ id: 'm1', text: 'An answer to the first. ' }])
    expect(speech.reading).toBe(null)
    server.newest.tell({ type: 'transcript', index: 7, text: 'And a second one.' })
    await settled()
    expect(sent).toEqual(['First thought.', 'And a second one.'])
    expect(speech.said).toEqual([])
  })

  it('does not read what a stopped turn still writes, and reads the new one', async () => {
    const { speech, chat, sent, reply, say } = await talking()
    reply([{ id: 'm1', turnId: 'old', text: 'Working on it. ' }])
    speech.finishSentence()
    let land = () => {}
    chat.send = (text) => new Promise((resolve) => {
      sent.push(text)
      land = () => resolve(null)
    })
    await say('Do something else.')
    reply([
      { id: 'm1', turnId: 'old', text: 'Working on it. Nearly there. ' },
      { id: 'm2', turnId: 'old', text: 'One more thing. ' },
      { id: 'm3', turnId: 'new', text: 'Here is something else. ' },
    ])
    land()
    await settled()
    expect(speech.said).toEqual(['Working on it.', 'Here is something else.'])
  })

  it('sends what was said during a send as one more message', async () => {
    const { server, chat, sent, say } = await talking()
    const landings: Array<() => void> = []
    chat.send = (text) => new Promise((resolve) => {
      sent.push(text)
      landings.push(() => resolve(null))
    })
    await say('One.')
    server.newest.tell({ type: 'transcript', index: 50, text: 'Two.' })
    server.newest.tell({ type: 'transcript', index: 51, text: 'Three.' })
    await settled()
    expect(sent).toEqual(['One.'])
    landings[0]!()
    await settled()
    expect(sent).toEqual(['One.', 'Two. Three.'])
  })

  it('reads nothing that was there before, and nothing when reading aloud is off', async () => {
    const old = { id: 'm0', turnId: 't0', text: 'Old news.', complete: true, commentary: false }
    const { speech, chat, talk, reply } = await talking({ before: { messages: [old] } })
    chat.readsAloud = false
    reply([old, { id: 'm1', text: 'Not aloud. ' }])
    expect(speech.said).toEqual([])
    expect(talk.status).toBe('thinking')
    chat.readsAloud = true
    reply([old, { id: 'm1', text: 'Not aloud. From here on. ' }])
    expect(speech.said).toEqual(['From here on.'])
    chat.readsAloud = false
    talk.readingAloudChanged()
    expect(speech.reading).toBe(null)
  })

  it('drops a remark nobody has heard yet once the answer begins', async () => {
    const { speech, reply } = await talking()
    const remark = { id: 'm1', turnId: 't', commentary: true, complete: true, text: 'Let me look. Reading the file. Now the tests. And the rest.' }
    reply([remark])
    expect(speech.reading).toBe('Let me look.')
    reply([remark, { id: 'm2', turnId: 't', text: 'It is fixed. ' }])
    while (speech.reading !== null) speech.finishSentence()
    expect(speech.said).toEqual(['Let me look.', 'Reading the file.', 'It is fixed.'])
  })

  it('says so when a turn ended with nothing to read, or with a question', async () => {
    const code = { id: 'm1', text: '```\nx = 1\n```', complete: true }
    const first = await talking()
    await first.say('Write it.')
    first.reply([code])
    first.reply([code], { running: false })
    await first.clock.pass(600)
    expect(first.speech.said).toEqual(['It is done. The answer is in the chat.'])

    const second = await talking()
    await second.say('Write it.')
    second.reply([])
    second.reply([], { running: false, waitsForPerson: true })
    await second.clock.pass(600)
    expect(second.speech.said).toEqual(['There is a question for you in the chat.'])
  })

  it('is not fooled by a turn whose state blinks', async () => {
    const { clock, speech, talk, reply, say } = await talking()
    await say('Go.')
    reply([])
    reply([], { running: false })
    await clock.pass(300)
    reply([])
    await clock.pass(1_000)
    expect(speech.said).toEqual([])
    expect(talk.status).toBe('thinking')
  })

  it('opens no utterance in a quiet room, and one that begins with the first word', async () => {
    const { microphone, server } = await talking()
    server.newest.tell({ type: 'stop_recording', reason: 'no_speech' })
    await settled()
    expect(server.newest.stoppedBecause).toBe('no_speech')
    server.newest.tell({ type: 'done' })
    await microphone.hear(QUIET, 5_000)
    expect(server.utterances).toHaveLength(1)
    await microphone.hear(VOICE, 100)
    expect(server.utterances).toHaveLength(2)
    // Half a second from before the voice, and all of the voice.
    expect(server.newest.bytes.length).toBeGreaterThanOrEqual(600 * 32)
    expect(server.newest.made.purpose).toBe('conversation')
  })

  it('tells the person what a send ran into, and goes on listening', async () => {
    const { chat, problems, talk, say } = await talking()
    chat.send = async () => 'Not connected.'
    await say('Hello.')
    expect(problems).toEqual(['Not connected.'])
    expect(talk.status).toBe('listening')
  })

  it('gives up when the server keeps refusing', async () => {
    const { server, clock, microphone, problems, talk } = await talking()
    server.createUtterance = async () => { throw new Error('the voice server is down') }
    server.newest.tell({ type: 'stop_recording', reason: 'no_speech' })
    server.newest.tell({ type: 'done' })
    await settled()
    for (let round = 0; round < 6 && talk.status !== 'ended'; round++) {
      await microphone.hear(VOICE, 100)
      await clock.pass(2_000)
      await microphone.hear(QUIET, 500)
    }
    expect(talk.status).toBe('ended')
    expect(problems).toHaveLength(3)
    expect(microphone.isOpen).toBe(false)
  })

  it('ends at once: silent, microphone off, words thrown away', async () => {
    const { microphone, server, speech, sent, talk, reply } = await talking()
    reply([{ id: 'm1', text: 'One is here. Two is here. ' }])
    talk.end()
    await settled()
    expect(speech.reading).toBe(null)
    expect(microphone.isOpen).toBe(false)
    expect(talk.status).toBe('ended')
    server.newest.tell({ type: 'transcript', index: 0, text: 'Too late.' })
    await settled()
    expect(sent).toEqual([])
    reply([{ id: 'm2', text: 'Nobody listens. ' }])
    expect(speech.reading).toBe(null)
  })

  it('ends by itself after ten quiet minutes', async () => {
    const { clock, problems, talk } = await talking()
    await clock.pass(10 * 60_000)
    expect(talk.status).toBe('ended')
    expect(problems[0]).toMatch(/quiet minutes/)
  })
})
