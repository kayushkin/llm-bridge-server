import { describe, expect, it } from 'vitest'
import { VoiceServerRefusal } from '../src/voice/audioStreamUploader'
import { bytesOfMilliseconds } from '../src/voice/recordedAudio'
import { VoiceIntakeClient } from '../src/voice/voiceIntakeClient'
import { VoiceUtterance } from '../src/voice/voiceUtterance'
import { FakeClock, FakeVoiceServer, settled, soundOf } from './fixtures/voiceFakes'

function speaking(earlierSound?: Int16Array) {
  const clock = new FakeClock()
  const server = new FakeVoiceServer()
  const heard: string[] = []
  const utterance = new VoiceUtterance({
    server,
    clock,
    purpose: 'dictation',
    earlierSound,
    listener: {
      hearing: (speech) => heard.push(`hearing ${speech}`),
      partialTranscript: (index, text) => heard.push(`partial ${index} ${text}`),
      transcript: (index, text) => heard.push(`words ${index} ${text}`),
      stopRequested: (reason) => heard.push(`stop ${reason}`),
      problem: (message) => heard.push(`problem ${message}`),
      ended: (problem) => heard.push(`ended ${problem}`),
    },
  })
  return { clock, server, heard, utterance }
}

describe('VoiceUtterance', () => {
  it('keeps the first words while the server is still answering, and asks for events before it sends sound', async () => {
    const { server, utterance } = speaking()
    let answer = () => {}
    server.beforeCreate = () => new Promise((resolve) => { answer = resolve })
    // The create was already under way; make a second one that waits.
    await settled()
    utterance.cancel()
    const slow = new VoiceUtterance({
      server, clock: new FakeClock(), purpose: 'dictation',
      listener: { hearing() {}, partialTranscript() {}, transcript() {}, stopRequested() {}, problem() {}, ended() {} },
    })
    await settled()
    server.calls.length = 0
    slow.addSound(soundOf(0.1, 500))
    await settled()
    expect(server.calls).toEqual([])
    answer()
    await settled()
    expect(server.calls).toEqual(['events', 'audio 0'])
    expect(server.newest.bytes).toHaveLength(bytesOfMilliseconds(500))
  })

  it('counts the sound before the press into when it began', async () => {
    const { clock, server } = speaking(soundOf(0.1, 600))
    await settled()
    expect(server.newest.made.speechStartedAtMs).toBe(clock.now() - 600)
    expect(server.newest.bytes).toHaveLength(bytesOfMilliseconds(600))
  })

  it('gives times in whole milliseconds, which is all the server takes', async () => {
    const { server, utterance } = speaking(new Int16Array(4_001))
    utterance.addSound(new Int16Array(1_003))
    utterance.stop('user')
    await settled()
    expect(Number.isInteger(server.newest.made.speechStartedAtMs)).toBe(true)
    expect(Number.isInteger(server.newest.endedAtMs)).toBe(true)
  })

  it('passes on the words, and those of a piece once', async () => {
    const { server, heard } = speaking()
    await settled()
    const tell = server.newest.tell.bind(server.newest)
    tell({ type: 'hearing', speech: true })
    tell({ type: 'partial_transcript', index: 0, text: 'what is' })
    tell({ type: 'transcript', index: 0, text: 'What is that?' })
    tell({ type: 'partial_transcript', index: 0, text: 'late' })
    tell({ type: 'transcript', index: 0, text: 'What is that?' })
    await settled()
    expect(heard).toEqual(['hearing true', 'partial 0 what is', 'words 0 What is that?'])
  })

  it('opens a dropped stream of events again and says nothing twice', async () => {
    const { clock, server, heard } = speaking()
    const events = server.events.bind(server)
    let opened = 0
    server.events = async function* (id, signal) {
      if (++opened === 1) {
        for await (const event of events(id, signal)) {
          yield event
          if (event.type === 'transcript') throw new TypeError('network error')
        }
      } else yield* events(id, signal)
    }
    await settled()
    server.newest.tell({ type: 'transcript', index: 0, text: 'One.' })
    await settled()
    server.newest.tell({ type: 'transcript', index: 1, text: 'Two.' })
    await clock.pass(500)
    expect(opened).toBe(2)
    expect(heard).toEqual(['words 0 One.', 'words 1 Two.'])
  })

  it('sends the rest before the stop, and ends when the server is done', async () => {
    const { server, heard, utterance } = speaking()
    await settled()
    utterance.addSound(soundOf(0.1, 40))
    utterance.stop('user')
    await settled()
    expect(server.calls).toEqual(['create', 'events', 'audio 0', 'stop user'])
    server.newest.tell({ type: 'transcript', index: 0, text: 'Bye.' })
    server.newest.tell({ type: 'done' })
    await settled()
    expect(heard).toEqual(['words 0 Bye.', 'ended null'])
  })

  it('does not wait for ever for a server that never says it is done', async () => {
    const { clock, heard, utterance } = speaking()
    await settled()
    utterance.stop('user')
    await clock.pass(12_000)
    expect(heard).toHaveLength(1)
    expect(heard[0]).toMatch(/^ended The voice server never said/)
  })

  it('tries a failed create again with the same id, and a refusal not at all', async () => {
    const tries: string[] = []
    const { clock, server, heard } = speaking()
    await settled()
    const make = (error: Error) => {
      tries.length = 0
      server.createUtterance = async (made) => {
        tries.push(made.clientUtteranceId)
        throw error
      }
      return new VoiceUtterance({
        server, clock, purpose: 'conversation',
        listener: { hearing() {}, partialTranscript() {}, transcript() {}, stopRequested() {}, problem() {}, ended: (problem) => heard.push(`ended ${problem}`) },
      })
    }
    make(new Error('Failed to fetch'))
    await clock.pass(5_000)
    expect(tries).toHaveLength(3)
    expect(new Set(tries).size).toBe(1)
    make(new VoiceServerRefusal('trigger must be one of …', 400))
    await clock.pass(5_000)
    expect(tries).toHaveLength(1)
    expect(heard).toEqual(['ended Failed to fetch', 'ended trigger must be one of …'])
  })

  it('is silent after a cancel, here and on the server', async () => {
    const { server, heard, utterance } = speaking()
    utterance.cancel()
    await settled()
    expect(server.newest.canceled).toBe(true)
    server.newest.tell({ type: 'transcript', index: 0, text: 'Nobody hears this.' })
    await settled()
    expect(heard).toEqual([])
  })
})

/** Answers each request in turn and keeps what was asked. */
function answering(...answers: Array<[number, unknown]>) {
  const requests: Array<{ url: string; init: RequestInit }> = []
  const client = new VoiceIntakeClient(async (url, init = {}) => {
    requests.push({ url, init })
    const [status, body] = answers.shift()!
    return new Response(typeof body === 'string' ? body : JSON.stringify(body), { status })
  }, '/api/voice', () => 5_000)
  return { client, requests }
}

describe('VoiceIntakeClient', () => {
  it('asks for exactly what the contract names', async () => {
    const { client, requests } = answering([201, { utterance_id: 'utterance_000001' }], [201, { utterance_id: 'utterance_000002' }])
    expect(await client.createUtterance({ clientUtteranceId: 'a', speechStartedAtMs: 4_000, purpose: 'dictation' })).toBe('utterance_000001')
    await client.createUtterance({ clientUtteranceId: 'b', speechStartedAtMs: 4_000, purpose: 'conversation' })
    expect(requests[0]!.url).toBe('/api/voice/utterances')
    expect((requests[0]!.init.headers as Record<string, string>)['X-Client-Now-Ms']).toBe('5000')
    expect(JSON.parse(requests[0]!.init.body as string)).toEqual({
      client_utterance_id: 'a',
      mode: 'long',
      strategy: 'endpoint',
      trigger: 'dash',
      trigger_detail: 'dictation',
      speech_started_at_ms: 4_000,
      audio_streaming: true,
      audio_format: 'pcm_s16le_16000_mono',
      target: { kind: 'transcript_only' },
    })
    expect(JSON.parse(requests[1]!.init.body as string)).toMatchObject({ mode: 'quick', trigger_detail: 'conversation' })
  })

  it('reads each answer to a piece of sound', async () => {
    const { client, requests } = answering(
      [200, { received_bytes: 3_200 }],
      [409, { expected_offset_bytes: 1_600 }],
      [409, { error: 'the recording was stopped', received_bytes: 1_600 }],
      [502, { error: 'speech-server is not answering', received_bytes: 6_400 }],
    )
    const chunk = new Uint8Array(3_200)
    expect(await client.sendAudio('utterance_000001', 0, chunk)).toEqual({ kind: 'received', receivedBytes: 3_200 })
    expect(requests[0]!.url).toBe('/api/voice/utterances/utterance_000001/audio-stream?offset_bytes=0')
    expect(await client.sendAudio('utterance_000001', 3_200, chunk)).toEqual({ kind: 'wrong_offset', expectedOffsetBytes: 1_600 })
    expect(await client.sendAudio('utterance_000001', 1_600, chunk)).toEqual({ kind: 'stopped' })
    expect(await client.sendAudio('utterance_000001', 3_200, chunk)).toEqual({ kind: 'received', receivedBytes: 6_400 })
  })

  it('tells a refusal from a fault that may pass, in the server’s words', async () => {
    const { client } = answering([400, { error: 'confirm_before_send needs a session' }], [502, '<html><title>502 Bad Gateway</title></html>'])
    const made = { clientUtteranceId: 'a', speechStartedAtMs: 1, purpose: 'dictation' } as const
    const refusal = await client.createUtterance(made).catch((error: unknown) => error)
    expect(refusal).toBeInstanceOf(VoiceServerRefusal)
    expect((refusal as Error).message).toBe('confirm_before_send needs a session')
    const fault = await client.createUtterance(made).catch((error: unknown) => error)
    expect(fault).not.toBeInstanceOf(VoiceServerRefusal)
    expect((fault as Error).message).toContain('Bad Gateway')
  })

  it('reads events cut anywhere, and leaves out those it has no use for', async () => {
    const wire = ': keep-alive\n\nevent: hearing\ndata: {"speech":true}\n\nevent: dispatch\ndata: {"a":1}\n\n' +
      'event: partial_transcript\ndata: {"index":0,"text":"größ"}\n\nevent: transcript\r\ndata: {"index":0,"text":"größer","turn_end":"detector","turn_complete_probability":0.97}\r\n\r\n' +
      'event: stop_recording\ndata: {"reason":"no_speech"}\n\nevent: error\ndata: {"message":"late"}\n\nevent: done\ndata: {}\n\n'
    const bytes = new TextEncoder().encode(wire)
    const client = new VoiceIntakeClient(async () => new Response(new ReadableStream({
      start(controller) {
        for (let start = 0; start < bytes.length; start += 7) controller.enqueue(bytes.slice(start, start + 7))
        controller.close()
      },
    })), '/api/voice')
    const events = []
    for await (const event of client.events('utterance_000001', new AbortController().signal)) events.push(event)
    expect(events).toEqual([
      { type: 'hearing', speech: true },
      { type: 'partial_transcript', index: 0, text: 'größ' },
      { type: 'transcript', index: 0, text: 'größer' },
      { type: 'stop_recording', reason: 'no_speech' },
      { type: 'error', message: 'late' },
      { type: 'done' },
    ])
  })
})
