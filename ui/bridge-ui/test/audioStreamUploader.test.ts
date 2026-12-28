import { describe, expect, it } from 'vitest'
import { AudioStreamUploader, VoiceServerRefusal, type AudioChunkAnswer } from '../src/voice/audioStreamUploader'
import { bytesOfMilliseconds, RecentAudio, RecordedAudio } from '../src/voice/recordedAudio'
import { FakeClock, settled, soundOf } from './fixtures/voiceFakes'

interface Request {
  offset: number
  bytes: number
  answer: (answer: AudioChunkAnswer) => void
  fail: (error: Error) => void
}

function uploading() {
  const clock = new FakeClock()
  const audio = new RecordedAudio()
  const requests: Request[] = []
  let inFlight = 0
  let mostInFlight = 0
  const uploader = new AudioStreamUploader({
    audio,
    clock,
    sendChunk: (offset, chunk) => new Promise<AudioChunkAnswer>((resolve, reject) => {
      mostInFlight = Math.max(mostInFlight, ++inFlight)
      requests.push({
        offset,
        bytes: chunk.length,
        answer: (answer) => { inFlight--; resolve(answer) },
        fail: (error) => { inFlight--; reject(error) },
      })
    }),
  })
  const record = (milliseconds: number) => {
    audio.add(soundOf(0.1, milliseconds))
    uploader.audioAdded()
  }
  return { clock, audio, requests, uploader, record, mostInFlight: () => mostInFlight }
}

const received = (receivedBytes: number): AudioChunkAnswer => ({ kind: 'received', receivedBytes })

describe('AudioStreamUploader', () => {
  it('waits for a little sound, then sends one request at a time with all that has gathered', async () => {
    const { requests, record, mostInFlight } = uploading()
    record(60)
    expect(requests).toHaveLength(0)
    record(40)
    expect(requests.map(({ offset, bytes }) => [offset, bytes])).toEqual([[0, bytesOfMilliseconds(100)]])
    record(200)
    expect(requests).toHaveLength(1)
    requests[0]!.answer(received(bytesOfMilliseconds(100)))
    await settled()
    expect([requests[1]!.offset, requests[1]!.bytes]).toEqual([bytesOfMilliseconds(100), bytesOfMilliseconds(200)])
    expect(mostInFlight()).toBe(1)
  })

  it('goes on from the byte the server names', async () => {
    const { requests, record } = uploading()
    record(200)
    requests[0]!.answer(received(bytesOfMilliseconds(200)))
    await settled()
    record(100)
    requests[1]!.answer({ kind: 'wrong_offset', expectedOffsetBytes: bytesOfMilliseconds(120) })
    await settled()
    expect([requests[2]!.offset, requests[2]!.bytes]).toEqual([bytesOfMilliseconds(120), bytesOfMilliseconds(180)])
  })

  it('tries a failed request again, waiting longer each time, and loses no sound', async () => {
    const { clock, requests, record } = uploading()
    record(100)
    requests[0]!.fail(new Error('Failed to fetch'))
    await clock.pass(249)
    expect(requests).toHaveLength(1)
    record(100)
    await clock.pass(1)
    expect([requests[1]!.offset, requests[1]!.bytes]).toEqual([0, bytesOfMilliseconds(200)])
    requests[1]!.fail(new Error('Failed to fetch'))
    await clock.pass(499)
    expect(requests).toHaveLength(2)
    await clock.pass(1)
    expect(requests).toHaveLength(3)
  })

  it('gives up after twenty seconds of failures', async () => {
    const { clock, requests, record, uploader } = uploading()
    let failure: unknown = null
    uploader.whenFailed((error) => { failure = error })
    record(100)
    for (let second = 0; second < 40 && failure === null; second++) {
      requests[requests.length - 1]!.fail(new Error('Failed to fetch'))
      await clock.pass(4_000)
    }
    expect(failure).toEqual(new Error('Failed to fetch'))
  })

  it('does not try a refusal again', async () => {
    const { clock, requests, record, uploader } = uploading()
    let failure: unknown = null
    uploader.whenFailed((error) => { failure = error })
    record(100)
    requests[0]!.fail(new VoiceServerRefusal('unknown utterance', 404))
    await clock.pass(10_000)
    expect(requests).toHaveLength(1)
    expect((failure as Error).message).toBe('unknown utterance')
  })

  it('sends the last bit however short, and finishes when the server has it', async () => {
    const { requests, record, uploader } = uploading()
    record(30)
    let finished = false
    void uploader.finish().then(() => { finished = true })
    expect(requests[0]!.bytes).toBe(bytesOfMilliseconds(30))
    await settled()
    expect(finished).toBe(false)
    requests[0]!.answer(received(bytesOfMilliseconds(30)))
    await settled()
    expect(finished).toBe(true)
  })

  it('sends nothing more once the server has stopped listening', async () => {
    const { requests, record, uploader } = uploading()
    record(100)
    requests[0]!.answer({ kind: 'stopped' })
    await settled()
    record(500)
    await uploader.finish()
    expect(requests).toHaveLength(1)
  })
})

describe('RecordedAudio', () => {
  it('gives back any stretch, low byte first', () => {
    const audio = new RecordedAudio()
    audio.add(Int16Array.from([0x0102, 0x0304]))
    audio.add(Int16Array.from([0x0506]))
    audio.add(Int16Array.from([0x0708, 0x090a]))
    expect([...audio.read(2, 6)]).toEqual([0x04, 0x03, 0x06, 0x05, 0x08, 0x07])
    expect([...audio.read(8, 100)]).toEqual([0x0a, 0x09])
    expect(audio.read(10, 100)).toHaveLength(0)
  })
})

describe('RecentAudio', () => {
  it('keeps only the newest sound, and gives it once', () => {
    const recent = new RecentAudio(100)
    for (let piece = 0; piece < 20; piece++) recent.add(new Int16Array(320).fill(piece))
    const taken = recent.take(50)
    expect(taken).toHaveLength(800)
    expect([taken[0], taken[799]]).toEqual([17, 19])
    expect(recent.take()).toHaveLength(0)
  })
})
