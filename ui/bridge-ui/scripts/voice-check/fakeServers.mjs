// A bridge with one chat in it, and a voice-intake that keeps to its contract:
// both made up, in memory, on one local port. Nothing real is ever called.
import { createServer } from 'node:http'

const json = (response, status, body) => {
  response.writeHead(status, { 'Content-Type': 'application/json' })
  response.end(JSON.stringify(body))
}
const eventStream = (response) => {
  response.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' })
  response.flushHeaders()
}
const bodyOf = (request) => new Promise((resolve) => {
  const pieces = []
  request.on('data', (piece) => pieces.push(piece))
  request.on('end', () => resolve(Buffer.concat(pieces)))
})
const pause = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds))

/** The voice server. It finds speech by loudness, and each piece of it "says"
 *  the next of `phrases`. `faults` holds what the client did against the
 *  contract. */
export function fakeVoiceServer() {
  const voice = { phrases: [], utterances: [], faults: [], refuseCreate: null }
  const FRAME_BYTES = 640 // 20 ms at 16 kHz
  const SPEECH = 0.02
  const THOUGHT_ENDS_AFTER_MS = 260
  const CONTINUATION_WINDOW_MS = 8_000

  const emit = (utterance, type, data, kept = true) => {
    const frame = `event: ${type}\ndata: ${JSON.stringify(data)}\n\n`
    if (kept) utterance.history.push(frame)
    for (const listener of utterance.listeners) listener.write(frame)
  }
  const finish = (utterance) => {
    if (utterance.over) return
    utterance.over = true
    if (utterance.piece) endPiece(utterance, 'stop')
    emit(utterance, 'done', {})
    for (const listener of utterance.listeners) listener.end()
  }
  const endPiece = (utterance, why) => {
    const { piece } = utterance
    utterance.piece = null
    emit(utterance, 'hearing', { speech: false })
    emit(utterance, 'transcript', { index: piece.index, text: piece.phrase, turn_end: why, turn_complete_probability: why === 'detector' ? 0.97 : null })
  }
  const listen = (utterance) => {
    while (utterance.heardBytes + FRAME_BYTES <= utterance.received.length) {
      const frame = utterance.received.subarray(utterance.heardBytes, utterance.heardBytes + FRAME_BYTES)
      utterance.heardBytes += FRAME_BYTES
      let sum = 0
      for (let index = 0; index < FRAME_BYTES; index += 2) sum += (frame.readInt16LE(index) / 32_768) ** 2
      const loud = Math.sqrt(sum / (FRAME_BYTES / 2)) > SPEECH
      utterance.loudness.push(Math.sqrt(sum / (FRAME_BYTES / 2)))
      const at = (utterance.heardBytes / 32)
      if (loud) {
        utterance.lastLoudMs = at
        if (!utterance.piece) {
          utterance.piece = { index: utterance.pieces++, phrase: voice.phrases.shift() ?? 'and one more thing', from: at, shown: 0 }
          emit(utterance, 'hearing', { speech: true })
        }
      }
      const { piece } = utterance
      if (piece) {
        const words = piece.phrase.split(' ')
        const spoken = Math.min(words.length, Math.floor((at - piece.from) / 220))
        if (spoken > piece.shown) {
          piece.shown = spoken
          emit(utterance, 'partial_transcript', { index: piece.index, text: words.slice(0, spoken).join(' ') }, false)
        }
        if (at - utterance.lastLoudMs >= THOUGHT_ENDS_AFTER_MS) endPiece(utterance, 'detector')
      } else if (utterance.asked.mode === 'quick' && !utterance.stopAsked && at - utterance.lastLoudMs > CONTINUATION_WINDOW_MS) {
        utterance.stopAsked = true
        emit(utterance, 'stop_recording', { reason: utterance.pieces > 0 ? 'continuation_window_closed' : 'no_speech' })
      }
    }
  }

  voice.handle = async (request, response, path, query) => {
    if (!request.headers['x-client-now-ms']) voice.faults.push(`${path} came without X-Client-Now-Ms`)
    if (path === '/utterances' && request.method === 'POST') {
      const asked = JSON.parse(await bodyOf(request))
      if (voice.refuseCreate) return json(response, voice.refuseCreate.status, { error: voice.refuseCreate.error })
      if (asked.target?.kind !== 'transcript_only' || asked.trigger !== 'dash' || !asked.audio_streaming || asked.audio_format !== 'pcm_s16le_16000_mono') {
        voice.faults.push(`an utterance was asked for as ${JSON.stringify(asked)}`)
      }
      if (!Number.isInteger(asked.speech_started_at_ms)) voice.faults.push(`speech_started_at_ms ${asked.speech_started_at_ms} is no whole number`)
      const utterance = {
        id: `utterance_${String(voice.utterances.length + 1).padStart(6, '0')}`, asked, received: Buffer.alloc(0), heardBytes: 0,
        history: [], listeners: new Set(), pieces: 0, piece: null, lastLoudMs: 0, loudness: [], chunks: [], receiving: false,
        over: false, stopReason: null, canceled: false, createdAt: Date.now(),
      }
      voice.utterances.push(utterance)
      return json(response, 201, { utterance_id: utterance.id })
    }
    const [, id, action] = path.match(/^\/utterances\/([^/]+)\/(events|audio-stream|stop|cancel)$/) ?? []
    const utterance = voice.utterances.find((each) => each.id === id)
    if (!utterance) return json(response, 404, { error: 'no such utterance' })
    if (action === 'events') {
      eventStream(response)
      for (const frame of utterance.history) response.write(frame)
      if (utterance.over) return response.end()
      utterance.listeners.add(response)
      request.on('close', () => utterance.listeners.delete(response))
      return
    }
    if (action === 'audio-stream') {
      if (utterance.receiving) voice.faults.push('two pieces of sound were on their way at once')
      // The browser sends the request for events and the first piece side by
      // side, so those two may arrive in either order.
      if (utterance.listeners.size === 0 && utterance.chunks.length > 0 && !utterance.over) {
        voice.faults.push(`${id}: sound came with nobody listening for events, at byte ${utterance.received.length} (stop: ${utterance.stopReason}, canceled: ${utterance.canceled})`)
      }
      utterance.receiving = true
      const piece = await bodyOf(request)
      utterance.receiving = false
      if (utterance.stopReason !== null || utterance.over) return json(response, 409, { error: 'the utterance has stopped' })
      const offset = Number(query.get('offset_bytes'))
      if (offset !== utterance.received.length) {
        return json(response, 409, { error: 'wrong offset', expected_offset_bytes: utterance.received.length })
      }
      if (piece.length === 0 || piece.length % 2 !== 0) voice.faults.push(`a piece of ${piece.length} bytes`)
      utterance.chunks.push({ bytes: piece.length, at: Date.now() })
      utterance.received = Buffer.concat([utterance.received, piece])
      json(response, 200, { received_bytes: utterance.received.length })
      listen(utterance)
      return
    }
    const asked = JSON.parse(await bodyOf(request))
    if (action === 'stop' && !Number.isInteger(asked.ended_at_ms)) voice.faults.push(`ended_at_ms ${asked.ended_at_ms} is no whole number`)
    json(response, 200, {})
    if (action === 'cancel') utterance.canceled = true
    else utterance.stopReason = asked.reason
    await pause(120)
    finish(utterance)
  }
  return voice
}

/** The bridge: one chat, which answers each message with the next of
 *  `replies`, a list of steps (`{ think }`, `{ say }`, `{ call }`). */
export function fakeBridge() {
  const bridge = { replies: [], sent: [], lastWordAt: [], interrupts: 0, unanswered: new Set() }
  const now = () => new Date().toISOString()
  const session = {
    session_id: 'br_1', state: 'idle', harness: 'claude_code', instance_id: 'inst-1', type: 'interactive', purpose: 'chat', mode: 'events',
    folder_name: '', display_name: 'Planning the garden', agent_id: '', principal_id: '', updated_at: now(), created_at: now(),
    status: { state: 'idle', reason: 'turn_ended', as_of: 1, changed_at: now() },
  }
  let lastEvent = 1
  const events = []
  const chatListeners = new Set()
  const listListeners = new Set()
  let generation = 0

  const emit = (type, body) => {
    const id = ++lastEvent
    const frame = `id: ${id}\nevent: ${type}\ndata: ${JSON.stringify({ type, harness: 'claude_code', bridge_session_id: 'br_1', timestamp: now(), ...body })}\n\n`
    events.push({ id, frame })
    for (const listener of chatListeners) listener.write(frame)
    return id
  }
  const setState = (state) => {
    const status = { state, reason: state === 'idle' ? 'turn_ended' : 'turn_started', as_of: ++lastEvent, changed_at: now() }
    Object.assign(session, { state, status, updated_at: now() })
    const frame = `id: ${lastEvent}\nevent: session_status\ndata: ${JSON.stringify({ type: 'session_status', bridge_session_id: 'br_1', status })}\n\n`
    events.push({ id: lastEvent, frame })
    for (const listener of chatListeners) listener.write(frame)
    for (const listener of listListeners) listener.write(`event: upsert\ndata: ${JSON.stringify({ session })}\n\n`)
  }
  const answer = async (turnId, steps) => {
    const replyNumber = bridge.sent.length - 1
    const mine = ++generation
    const interrupted = () => mine !== generation
    setState('model_generating')
    let messageNumber = 0
    let last = ''
    let messageId = ''
    for (const step of steps) {
      if (step.wait) await pause(step.wait)
      if (interrupted()) return
      if (step.think || step.say) {
        messageId = `msg_${turnId}_${++messageNumber}`
        const [type, field, text] = step.think ? ['thinking_delta', 'thinking', step.think] : ['text_delta', 'text', step.say]
        for (const piece of text.match(/\S+\s*/g)) {
          await pause(step.pace ?? 45)
          if (interrupted()) return
          emit('stream', { turn_id: turnId, message_id: messageId, stream: { message_id: messageId, delta: { index: 0, type, [field]: piece } } })
        }
        if (step.say) {
          last = step.say
          emit('block', { turn_id: turnId, message_id: messageId, block: { index: 0, message_id: messageId, block: { type: 'text', text_block: { text: step.say } } } })
        }
      } else if (step.call) {
        const toolId = `tool_${turnId}_${messageNumber}`
        emit('tool_call', { turn_id: turnId, message_id: messageId, tool_call: { tool_id: toolId, name: 'Bash', input: { command: step.call }, message_id: messageId } })
        await pause(300)
        emit('tool_result', { turn_id: turnId, message_id: messageId, tool_result: { tool_id: toolId, name: '', output: 'the output of the command' } })
      }
    }
    if (interrupted()) return
    bridge.lastWordAt[replyNumber] = Date.now()
    emit('result', { turn_id: turnId, message_id: messageId, result: { text: last } })
    setState('idle')
  }

  const summary = () => ({
    sessionId: session.session_id, state: session.state, harness: session.harness, instanceId: session.instance_id, type: session.type,
    purpose: session.purpose, mode: session.mode, folderName: '', displayName: session.display_name, agentId: '', principalId: '',
    updatedAt: session.updated_at, createdAt: session.created_at, harnessSessionId: '', managerSessionId: '', status: session.status, spendUsd: 0,
  })
  const turnModel = () => ({ sessionId: 'br_1', turns: [], entries: {}, validator: { maxEventId: 0, eventCount: 0, updatedAt: now() }, more: false })

  bridge.handle = async (request, response, path) => {
    const route = `${request.method} ${path}`
    if (route === 'GET /session-events') {
      eventStream(response)
      response.write('event: hello\ndata: {"resume":"none"}\n\n')
      listListeners.add(response)
      request.on('close', () => listListeners.delete(response))
      return
    }
    if (route === 'GET /sessions/br_1/events') {
      eventStream(response)
      const after = Number(request.headers['last-event-id'] ?? 0)
      for (const event of events) if (event.id > after) response.write(event.frame)
      chatListeners.add(response)
      request.on('close', () => chatListeners.delete(response))
      return
    }
    if (route === 'POST /sessions/br_1/send') {
      const { message, client_request_id: clientRequestId } = JSON.parse(await bodyOf(request))
      bridge.sent.push({ message, at: Date.now(), whileRunning: session.state !== 'idle' })
      const turnId = `turn_${bridge.sent.length}`
      const messageId = `msg_${turnId}_asked`
      json(response, 200, { status: 'sent', message_id: messageId })
      emit('user_message', { turn_id: turnId, message_id: messageId, client_request_id: clientRequestId, result: { text: message } })
      void answer(turnId, bridge.replies.shift() ?? [{ say: 'Yes.' }])
      return
    }
    if (route === 'POST /sessions/br_1/interrupt') {
      bridge.interrupts++
      generation++
      setState('idle')
      return json(response, 200, {})
    }
    if (route === 'GET /sessions/summary' || route === 'POST /sessions/summary') return json(response, 200, { sessions: [summary()], next: null, revision: '1' })
    if (route === 'GET /sessions/recent-bundle') return json(response, 200, { sessions: [{ summary: summary(), model: turnModel(), stream: { head: 0 } }] })
    if (route === 'POST /sessions/validators') return json(response, 200, {})
    if (route === 'GET /sessions/br_1/messages') return json(response, 200, { model: turnModel(), stream: { head: 0 } })
    if (route === 'GET /folders') return json(response, 200, { folders: [], folder_order: [] })
    if (route === 'GET /instances') return json(response, 200, [{ id: 'inst-1', name: 'local', harness_type: 'claude_code', enabled: true, machine: { id: 'machine-1', name: 'laptop', transport: 'local' } }])
    if (route === 'GET /machines') return json(response, 200, [{ id: 'machine-1', name: 'laptop', transport: 'local' }])
    if (route === 'GET /harnesses') return json(response, 200, [{ name: 'claude_code', label: 'Claude Code', available: true, capabilities: [] }])
    if (route === 'GET /sessions/br_1') return json(response, 200, { ...session, harness_config: {} })
    if (route === 'GET /sessions/br_1/message-queue') return json(response, 200, { revision: 0, paused: false, messages: [] })
    if (route === 'GET /sessions/br_1/git/repos') return json(response, 200, { repos: [] })
    if (route === 'GET /instances/inst-1/status') return json(response, 200, { reachable: true, last_checked: now() })
    if (route === 'GET /sessions/br_1/placement') { response.writeHead(204); return response.end() }
    if (route === 'GET /server') return json(response, 200, { id: 'server_01', name: 'laptop' })
    for (const [pattern, empty] of [[/^GET \/(signals|loose-ends|session-briefs|peer-messages|models|peer-connections|sessions\/principals|sessions\/br_1\/(files|actions|chat-links|goal-runs|hooks\/pending))$/, []], [/^GET \/bridge-prefs$/, {}]]) {
      if (pattern.test(route)) return json(response, 200, empty)
    }
    bridge.unanswered.add(route)
    return json(response, 404, { error: 'the check’s bridge does not have this route' })
  }
  return bridge
}

export async function startServers(assets) {
  const voice = fakeVoiceServer()
  const bridge = fakeBridge()
  const server = createServer((request, response) => {
    const { pathname, searchParams } = new URL(request.url, 'http://localhost')
    if (pathname.startsWith('/api/voice/')) return void voice.handle(request, response, pathname.slice('/api/voice'.length), searchParams)
    if (pathname.startsWith('/api/bridge/')) return void bridge.handle(request, response, pathname.slice('/api/bridge'.length), searchParams)
    const asset = assets.get(pathname) ?? (pathname.startsWith('/assets/') ? null : assets.get('/'))
    if (!asset) return json(response, 404, { error: 'no such file' })
    response.writeHead(200, { 'Content-Type': asset.type })
    response.end(asset.contents)
  })
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  return { voice, bridge, server, origin: `http://localhost:${server.address().port}` }
}
