import { readableErrorBody } from '@kayushkin/chat-core'
import type { FetchFn } from '../types'
import { VoiceServerRefusal, type AudioChunkAnswer } from './audioStreamUploader'

/** What this browser asks voice-intake for: the words of what it hears, sent
 *  back as events and to nobody else. The chat then does its own sending. */
export interface NewUtterance {
  /** Made here, so a request sent twice makes one utterance. */
  clientUtteranceId: string
  /** When the first byte of the sound was heard. */
  speechStartedAtMs: number
  /** `dictation`: thought after thought, however long the person pauses.
   *  `conversation`: the server asks for a stop some seconds after the last
   *  one, so an open microphone in a quiet room sends nothing. */
  purpose: UtterancePurpose
}

export type UtterancePurpose = 'dictation' | 'conversation'

/** voice-intake's word for each: a `long` recording whose words go nowhere is
 *  what it calls dictation. */
const MODE_OF_PURPOSE: Record<UtterancePurpose, 'quick' | 'long'> = { dictation: 'long', conversation: 'quick' }

/** Why the microphone stopped: the person, the reply being read aloud, or the
 *  reason the server gave when it asked for the stop. */
export type StopReason = 'user' | 'reply_playing' | 'max_duration' | ServerStopReason
export type ServerStopReason = 'continuation_window_closed' | 'no_speech' | 'segment_limit' | 'not_for_assistant'

export type UtteranceEvent =
  /** Somebody is speaking, or has stopped. */
  | { type: 'hearing'; speech: boolean }
  /** The words so far in the piece of speech `index`; the next one replaces it. */
  | { type: 'partial_transcript'; index: number; text: string }
  /** A finished thought. The text is empty when there was sound and no words. */
  | { type: 'transcript'; index: number; text: string }
  /** The server wants no more sound: stop, and give this reason back. */
  | { type: 'stop_recording'; reason: string }
  | { type: 'error'; message: string }
  | { type: 'done' }

const AUDIO_FORMAT = 'pcm_s16le_16000_mono'

/** voice-intake's routes for one browser, under the address its host gives. */
export class VoiceIntakeClient {
  private readonly fetchFn: FetchFn
  private readonly basePath: string
  private readonly now: () => number

  constructor(fetchFn: FetchFn, basePath: string, now: () => number = () => Date.now()) {
    this.fetchFn = fetchFn
    this.basePath = basePath
    this.now = now
  }

  async createUtterance(utterance: NewUtterance): Promise<string> {
    const response = await this.post('/utterances', {
      client_utterance_id: utterance.clientUtteranceId,
      mode: MODE_OF_PURPOSE[utterance.purpose],
      strategy: 'endpoint',
      trigger: 'dash',
      trigger_detail: utterance.purpose,
      speech_started_at_ms: utterance.speechStartedAtMs,
      audio_streaming: true,
      audio_format: AUDIO_FORMAT,
      target: { kind: 'transcript_only' },
    })
    if (!response.ok) throw await refusalOf(response)
    const { utterance_id: utteranceId } = await response.json() as { utterance_id?: unknown }
    if (typeof utteranceId !== 'string' || utteranceId === '') throw new Error('the voice server gave the utterance no id')
    return utteranceId
  }

  async sendAudio(utteranceId: string, offsetBytes: number, chunk: Uint8Array<ArrayBuffer>): Promise<AudioChunkAnswer> {
    const response = await this.fetchFn(`${this.address(utteranceId)}/audio-stream?offset_bytes=${offsetBytes}`, {
      method: 'POST',
      headers: { ...this.clockHeader(), 'Content-Type': 'application/octet-stream' },
      body: chunk,
    })
    if (response.ok) {
      const answer = await response.json() as { received_bytes: number }
      return { kind: 'received', receivedBytes: answer.received_bytes }
    }
    const body = await response.text()
    const answer = jsonObject(body)
    if (response.status === 409) {
      if (typeof answer?.expected_offset_bytes === 'number') {
        return { kind: 'wrong_offset', expectedOffsetBytes: answer.expected_offset_bytes }
      }
      return { kind: 'stopped' }
    }
    // Its speech detector failed on this piece, but it kept the sound.
    if (response.status === 502 && typeof answer?.received_bytes === 'number') {
      return { kind: 'received', receivedBytes: answer.received_bytes }
    }
    throw failureOf(response.status, body)
  }

  async stop(utteranceId: string, endedAtMs: number, reason: string): Promise<void> {
    const response = await this.post(`/utterances/${encodeURIComponent(utteranceId)}/stop`, { ended_at_ms: endedAtMs, reason })
    if (!response.ok) throw await refusalOf(response)
  }

  async cancel(utteranceId: string): Promise<void> {
    const response = await this.post(`/utterances/${encodeURIComponent(utteranceId)}/cancel`, {})
    if (!response.ok) throw await refusalOf(response)
  }

  /** The utterance's events, all of them from the start and then as they
   *  happen, until the server closes the stream. */
  async *events(utteranceId: string, signal: AbortSignal): AsyncGenerator<UtteranceEvent> {
    const response = await this.fetchFn(`${this.address(utteranceId)}/events`, {
      headers: { ...this.clockHeader(), Accept: 'text/event-stream' },
      signal,
      cache: 'no-store',
    })
    if (!response.ok) throw await refusalOf(response)
    if (!response.body) throw new Error('the voice server sent no events')
    for await (const frame of serverSentEvents(response.body)) {
      const event = utteranceEventOf(frame.type, frame.data)
      if (event) yield event
    }
  }

  private address(utteranceId: string): string {
    return `${this.basePath}/utterances/${encodeURIComponent(utteranceId)}`
  }

  private post(path: string, body: unknown): Promise<Response> {
    return this.fetchFn(this.basePath + path, {
      method: 'POST',
      headers: { ...this.clockHeader(), 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
  }

  /** voice-intake reads every time we send against this, since a person's
   *  clock can be minutes from the server's. */
  private clockHeader(): Record<string, string> {
    return { 'X-Client-Now-Ms': String(this.now()) }
  }
}

/** An event the chat acts on, or null for one it has no use for. */
export function utteranceEventOf(type: string, data: string): UtteranceEvent | null {
  switch (type) {
    case 'hearing':
      return { type, speech: (JSON.parse(data) as { speech: boolean }).speech }
    case 'partial_transcript':
    case 'transcript': {
      const { index, text } = JSON.parse(data) as { index: number; text: string }
      return { type, index, text }
    }
    case 'stop_recording':
      return { type, reason: (JSON.parse(data) as { reason: string }).reason }
    case 'error':
      return { type, message: (JSON.parse(data) as { message: string }).message }
    case 'done':
      return { type }
    default:
      return null
  }
}

async function* serverSentEvents(body: ReadableStream<Uint8Array>): AsyncGenerator<{ type: string; data: string }> {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let unread = ''
  let type = ''
  let data: string[] = []
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) return
      unread += decoder.decode(value, { stream: true })
      const lines = unread.split('\n')
      unread = lines.pop()!
      for (const line of lines.map((whole) => whole.replace(/\r$/, ''))) {
        if (line === '') {
          if (type !== '') yield { type, data: data.join('\n') }
          type = ''
          data = []
        } else if (line.startsWith('event:')) type = line.slice(6).trim()
        else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''))
      }
    }
  } finally {
    // Lets go of the connection when the reader stops early.
    await reader.cancel().catch(() => {})
  }
}

function jsonObject(body: string): Record<string, unknown> | null {
  try {
    const value: unknown = JSON.parse(body)
    return typeof value === 'object' && value !== null ? value as Record<string, unknown> : null
  } catch {
    return null
  }
}

async function refusalOf(response: Response): Promise<Error> {
  return failureOf(response.status, await response.text())
}

/** The server's own words. A 4xx is an answer and stands; a 5xx or a proxy's
 *  error page may pass, so it is a plain error and is tried again. */
function failureOf(status: number, body: string): Error {
  const said = jsonObject(body)?.error
  const message = typeof said === 'string' && said !== '' ? said : readableErrorBody(body) || `HTTP ${status}`
  return status >= 400 && status < 500 && status !== 408 && status !== 429
    ? new VoiceServerRefusal(message, status)
    : new Error(message)
}
