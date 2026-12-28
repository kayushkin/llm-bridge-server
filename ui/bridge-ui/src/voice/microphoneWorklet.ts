/** The name the worklet registers its processor under. */
export const MICROPHONE_CAPTURE_PROCESSOR = 'bridge-microphone-capture'

/** The piece of the capture that runs on the browser's audio thread, where a
 *  busy page cannot make it drop sound. It mixes the channels to one, gathers
 *  20 ms and hands it to the page; the page does the rest.
 *
 *  It is source text because an AudioWorklet loads its code from an address of
 *  its own, and a library a host bundles has none to give it. */
const microphoneCaptureSource = `
class MicrophoneCapture extends AudioWorkletProcessor {
  constructor() {
    super()
    this.batch = new Float32Array(Math.round(sampleRate / 50))
    this.filled = 0
  }
  process(inputs) {
    const channels = inputs[0]
    if (!channels || channels.length === 0) return true
    for (let index = 0; index < channels[0].length; index++) {
      let sum = 0
      for (const channel of channels) sum += channel[index]
      this.batch[this.filled++] = sum / channels.length
      if (this.filled === this.batch.length) {
        this.port.postMessage(this.batch, [this.batch.buffer])
        this.batch = new Float32Array(Math.round(sampleRate / 50))
        this.filled = 0
      }
    }
    return true
  }
}
registerProcessor('${MICROPHONE_CAPTURE_PROCESSOR}', MicrophoneCapture)
`

export async function addMicrophoneCapture(context: AudioContext): Promise<void> {
  const address = URL.createObjectURL(new Blob([microphoneCaptureSource], { type: 'text/javascript' }))
  try {
    await context.audioWorklet.addModule(address)
  } finally {
    URL.revokeObjectURL(address)
  }
}
