import { SentenceCutter } from './sentenceCutter'
import { spokenText } from './spokenText'
import type { SpeechOutput } from './speechOutput'

/** One message of the reply, as far as it has been written. */
export interface ReplyMessage {
  id: string
  turnId: string
  text: string
  /** Its last word is here. A message can stay false to the end of the turn:
   *  some harnesses never say that one is whole. */
  complete: boolean
  /** The harness itself marked it as a remark on the way to the answer. */
  commentary: boolean
}

interface SentenceToRead {
  messageId: string
  text: string
}

/** How many sentences the voice holds at a time. The second is given early so
 *  a voice that can prepare it leaves no gap. */
const SENTENCES_GIVEN_AHEAD = 2

export interface ReplyReaderOptions {
  speech: SpeechOutput
  /** Called when the voice begins, and when it falls silent. */
  readingChanged: (reading: boolean) => void
  problem: (message: string) => void
}

/** Reads a reply aloud as it is written, sentence by sentence, and can be
 *  stopped in the middle of a word, to go on from that sentence or to forget
 *  the rest. */
export class ReplyReader {
  private readonly options: ReplyReaderOptions
  private readonly cutters = new Map<string, SentenceCutter>()
  private readonly ignoredMessages = new Set<string>()
  private readonly waiting: SentenceToRead[] = []
  /** Given to the voice. The first is the one being read. */
  private given: SentenceToRead[] = []
  private held = false
  private recent: string[] = []
  private messagesReadFrom = new Set<string>()

  constructor(options: ReplyReaderOptions) {
    this.options = options
  }

  get isReading(): boolean {
    return this.given.length > 0
  }

  /** Whether anything is read or waits to be. */
  get hasMoreToRead(): boolean {
    return this.given.length > 0 || this.waiting.length > 0
  }

  /** What was read out last, for telling its echo from a person. */
  get recentlyRead(): string {
    return this.recent.join(' ')
  }

  /** Whether any of these messages gave a sentence to read. */
  readAnyOf(messages: readonly ReplyMessage[]): boolean {
    return messages.some((message) => this.messagesReadFrom.has(message.id))
  }

  /** The reply has grown. `aloud` false: take note of it and say nothing. */
  follow(messages: readonly ReplyMessage[], aloud: boolean): void {
    for (const [index, message] of messages.entries()) {
      if (this.ignoredMessages.has(message.id)) continue
      let cutter = this.cutters.get(message.id)
      if (!cutter) {
        if (message.text === '') continue
        cutter = new SentenceCutter()
        this.cutters.set(message.id, cutter)
        this.forgetUnreadCommentary(messages.slice(0, index))
      }
      for (const sentence of cutter.read(message.text, message.complete)) {
        const text = spokenText(sentence)
        if (text === '' || !aloud) continue
        this.messagesReadFrom.add(message.id)
        this.waiting.push({ messageId: message.id, text })
      }
    }
    this.readOn()
  }

  /** Read something that is not in the reply. */
  say(text: string): void {
    this.waiting.push({ messageId: '', text })
    this.readOn()
  }

  ignore(messages: readonly ReplyMessage[]): void {
    for (const message of messages) this.ignoredMessages.add(message.id)
  }

  /** Be silent at once, and keep the place. */
  hold(): void {
    this.held = true
    if (this.given.length === 0) return
    this.waiting.unshift(...this.given)
    this.given = []
    this.options.speech.stop()
    this.options.readingChanged(false)
  }

  /** Go on from the start of the sentence that was cut off. */
  goOn(): void {
    this.held = false
    this.readOn()
  }

  /** Be silent at once and forget the rest of everything written so far. */
  dropTheRest(): void {
    for (const id of this.cutters.keys()) this.ignoredMessages.add(id)
    this.waiting.length = 0
    this.held = false
    if (this.given.length === 0) return
    this.given = []
    this.options.speech.stop()
    this.options.readingChanged(false)
  }

  /** The answer has begun, so remarks on the way to it are no longer news. */
  private forgetUnreadCommentary(earlier: readonly ReplyMessage[]): void {
    const remarks = new Set(earlier.filter((message) => message.commentary).map((message) => message.id))
    for (let index = this.waiting.length - 1; index >= 0; index--) {
      if (remarks.has(this.waiting[index]!.messageId)) this.waiting.splice(index, 1)
    }
  }

  private readOn(): void {
    if (this.held) return
    while (this.given.length < SENTENCES_GIVEN_AHEAD) {
      const sentence = this.waiting.shift()
      if (!sentence) return
      const wasSilent = this.given.length === 0
      this.given.push(sentence)
      if (wasSilent) this.options.readingChanged(true)
      const over = () => {
        // After a hold or a drop the voice's own late events mean nothing.
        const position = this.given.indexOf(sentence)
        if (position === -1) return
        this.given.splice(position, 1)
        this.readOn()
        if (this.given.length === 0) this.options.readingChanged(false)
      }
      this.options.speech.say(sentence.text, {
        started: () => {
          this.recent = [...this.recent.slice(-2), sentence.text]
        },
        finished: over,
        failed: (message) => {
          this.options.problem(message)
          over()
        },
      })
    }
  }
}
