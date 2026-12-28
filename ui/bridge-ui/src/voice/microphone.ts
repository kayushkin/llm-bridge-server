import { addMicrophoneCapture, MICROPHONE_CAPTURE_PROCESSOR } from './microphoneWorklet'
import { PcmResampler } from './pcmResampler'

export type MicrophoneProblem =
  | 'not_https'
  | 'not_supported'
  | 'permission_refused'
  | 'no_microphone'
  | 'microphone_busy'
  | 'microphone_failed'

/** What to tell the person, and what they can do about it. */
const MICROPHONE_PROBLEM_TEXT: Record<MicrophoneProblem, string> = {
  not_https: 'The browser gives the microphone only to pages opened over https. Open this page at its https address.',
  not_supported: 'This browser cannot record sound from a page.',
  permission_refused: 'The browser is not allowed to use the microphone here. Allow it in the site’s settings, beside the address, then try again.',
  no_microphone: 'No microphone was found. Plug one in or turn it on, then try again.',
  microphone_busy: 'The microphone could not be opened. Another program may be using it.',
  microphone_failed: 'The microphone could not be started.',
}

export class MicrophoneError extends Error {
  readonly problem: MicrophoneProblem

  constructor(problem: MicrophoneProblem, detail?: string) {
    super(detail ? `${MICROPHONE_PROBLEM_TEXT[problem]} (${detail})` : MICROPHONE_PROBLEM_TEXT[problem])
    this.name = 'MicrophoneError'
    this.problem = problem
  }
}

/** An open microphone. It gives 16 kHz samples about 50 times a second. */
export interface Microphone {
  close(): void
}

export interface MicrophoneListener {
  sound(samples: Int16Array): void
  /** It stopped by itself: unplugged, or taken away in the browser's settings. */
  lost(problem: string): void
}

export type OpenMicrophone = (listener: MicrophoneListener) => Promise<Microphone>

/** Which problem a refused `getUserMedia` was. */
export function microphoneProblemOf(error: unknown): MicrophoneError {
  const name = error instanceof Error || error instanceof DOMException ? error.name : ''
  switch (name) {
    case 'NotAllowedError':
    case 'SecurityError':
      return new MicrophoneError('permission_refused')
    case 'NotFoundError':
    case 'OverconstrainedError':
      return new MicrophoneError('no_microphone')
    case 'NotReadableError':
    case 'AbortError':
      return new MicrophoneError('microphone_busy')
    default:
      return new MicrophoneError('microphone_failed', error instanceof Error ? error.message : String(error))
  }
}

export const openBrowserMicrophone: OpenMicrophone = async (listener) => {
  if (!window.isSecureContext) throw new MicrophoneError('not_https')
  if (!navigator.mediaDevices?.getUserMedia || typeof AudioWorkletNode === 'undefined') {
    throw new MicrophoneError('not_supported')
  }
  // Made within the click, so the browser lets it run.
  const context = new AudioContext({ latencyHint: 'interactive' })
  let stream: MediaStream | null = null
  let closed = false
  const close = () => {
    closed = true
    stream?.getTracks().forEach((track) => {
      track.onended = null
      track.stop()
    })
    if (context.state !== 'closed') void context.close()
  }
  try {
    const [granted] = await Promise.all([
      navigator.mediaDevices.getUserMedia({
        audio: {
          // 'all' also takes out what other programs play, the browser's own
          // reading voice among them, where the browser can do that. One that
          // does not know the word reads it as true.
          echoCancellation: { ideal: 'all' } as unknown as ConstrainBoolean,
          noiseSuppression: true,
          autoGainControl: true,
          channelCount: { ideal: 1 },
        },
      }).then((answer) => {
        stream = answer
        // The capture code failed to load while the person was still asked.
        if (closed) close()
        return answer
      }),
      addMicrophoneCapture(context),
    ])
    const track = granted.getAudioTracks()[0]
    if (!track) throw new MicrophoneError('no_microphone')
    const capture = new AudioWorkletNode(context, MICROPHONE_CAPTURE_PROCESSOR, { numberOfInputs: 1, numberOfOutputs: 1 })
    const resampler = new PcmResampler(context.sampleRate)
    capture.port.onmessage = (event: MessageEvent<Float32Array>) => {
      const samples = resampler.push(event.data)
      if (samples.length > 0) listener.sound(samples)
    }
    track.onended = () => {
      close()
      listener.lost('The microphone stopped. It was unplugged, or the browser took it back.')
    }
    context.createMediaStreamSource(granted).connect(capture)
    // Safari runs a worklet only when it leads to the speakers. It writes
    // nothing, so nothing is heard.
    capture.connect(context.destination)
    if (context.state === 'suspended') await context.resume()
    return { close }
  } catch (error) {
    close()
    throw error instanceof MicrophoneError ? error : microphoneProblemOf(error)
  }
}
