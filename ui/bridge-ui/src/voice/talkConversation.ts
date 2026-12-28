import type { Microphone, OpenMicrophone } from './microphone'
import { millisecondsOfSamples, RecentAudio } from './recordedAudio'
import { ReplyReader, type ReplyMessage } from './replyReader'
import { InterruptionDetector, loudnessOf, meterLevelOf, RoomNoise, VoiceOnsetDetector } from './soundLevel'
import type { SpeechOutput } from './speechOutput'
import { isEchoOf } from './spokenText'
import type { VoiceClock } from './voiceClock'
import { messageOf, VoiceUtterance, type VoiceServer } from './voiceUtterance'

export type TalkStatus =
  /** The browser is opening the microphone, or asking whether it may. */
  | 'starting'
  | 'listening'
  /** The person is speaking. */
  | 'hearing'
  /** Their words are sent, and nothing of the reply can be read yet. */
  | 'thinking'
  | 'speaking'
  | 'ended'

/** The open chat's reply as it stands. */
export interface ReplySnapshot {
  /** The assistant's messages in the order they were written. */
  messages: readonly ReplyMessage[]
  /** A turn is running. */
  running: boolean
  /** The chat waits for the person to answer a question or allow something. */
  waitsForPerson: boolean
}

export interface TalkListener {
  status(status: TalkStatus): void
  /** The person's words as they are heard. */
  words(text: string): void
  /** How loud the person is now, 0 to 1. */
  level(level: number): void
  /** Something went wrong, in words for the person. */
  problem(message: string): void
}

/** How much of the sound before a voice was noticed goes with it. */
const SOUND_BEFORE_VOICE_MS = 600
/** The same when it was noticed over the reading: shorter, since what comes
 *  before is the reading itself. */
const SOUND_BEFORE_INTERRUPTION_MS = 450
/** The room still rings with the reading's last word for about this long. */
const READING_ECHO_MS = 350
/** Something stopped the reading, and in this long the server heard no words
 *  in it: it was a cough or a door, so the reading goes on. */
const FALSE_ALARM_MS = 2_500
/** A turn's state can blink between two frames, and it travels apart from the
 *  words, so "over" can arrive before the last of them. A turn is over once
 *  its state has said so for this long. */
const TURN_END_SETTLES_MS = 600
/** How long after a send the reply may take to begin. */
const REPLY_BEGINS_WITHIN_MS = 20_000
/** With nobody speaking for this long the microphone goes off by itself. */
const QUIET_ENDS_TALK_MS = 10 * 60_000
/** Utterances that failed one after another before Talk gives up. */
const FAILURES_BEFORE_GIVING_UP = 3

export interface TalkConversationOptions {
  openMicrophone: OpenMicrophone
  server: VoiceServer
  clock: VoiceClock
  speech: SpeechOutput
  readsAloud: () => boolean
  /** Send this into the chat the way its message box would. Answers null
   *  when it went, or what went wrong. */
  send: (words: string) => Promise<string | null>
  listener: TalkListener
}

/** A spoken conversation in the open chat. The microphone stays open and there
 *  is one state behind everything:
 *
 *  - It listens. When a voice begins, sound goes to the server, together with
 *    the last moments before it.
 *  - The server says a thought is finished. Its words are sent into the chat,
 *    and whatever was being read or written before is no longer read.
 *  - The reply is read aloud as it is written. While it is, no sound goes to
 *    the server; it is only watched for a voice above the reading's own echo.
 *  - Such a voice stops the reading in the middle of a word. If words come of
 *    it they are sent; if not, the reading goes on from that sentence. */
export class TalkConversation {
  private readonly options: TalkConversationOptions
  private microphone: Microphone | null = null
  private ended = false
  private shown: TalkStatus = 'starting'
  private utterance: VoiceUtterance | null = null
  private utterancesMade = 0
  private failuresInARow = 0

  private personSpeaks = false
  private cancelFalseAlarmWatch = () => {}
  /** How loud it was when the reading was stopped, until words come of it. */
  private interruptedByLoudness: number | null = null
  private interruptedReading = ''

  private readonly recent = new RecentAudio(SOUND_BEFORE_VOICE_MS)
  private readonly room = new RoomNoise()
  private readonly onset = new VoiceOnsetDetector(this.room)
  private readonly interruption = new InterruptionDetector(this.room)
  /** While set, the sound may be the reading's own last word. */
  private readingRings = false
  private cancelReadingRings = () => {}

  private readonly reader: ReplyReader
  private reply: ReplySnapshot | null = null
  private readonly thoughtsToSend: string[] = []
  private sending = false
  /** Turns that were being written when the person spoke: while the stop is on
   *  its way, what they still add is not read. */
  private turnsCutOff = new Set<string>()
  private replyExpected = false
  private cancelReplyWatch = () => {}
  private messagesBeforeTurn = new Set<string>()
  private cancelTurnEndWatch = () => {}
  private turnUnderWay = false
  /** Something of the reply that is under way has been read aloud. */
  private replyWasRead = false
  private cancelQuietWatch = () => {}

  constructor(options: TalkConversationOptions) {
    this.options = options
    this.reader = new ReplyReader({
      speech: options.speech,
      readingChanged: (reading) => (reading ? this.readingBegan() : this.readingFellSilent()),
      problem: (message) => options.listener.problem(message),
    })
    void this.start()
  }

  get status(): TalkStatus {
    return this.shown
  }

  /** The chat has changed. What is there on the first call is old and is never
   *  read aloud. */
  replyChanged(reply: ReplySnapshot): void {
    if (this.ended) return
    const first = this.reply === null
    const before = this.reply
    this.reply = reply
    if (first) {
      this.reader.ignore(reply.messages)
      this.rememberMessages()
      this.turnUnderWay = reply.running
      this.show()
      return
    }
    if (this.turnsCutOff.size > 0) {
      this.reader.ignore(reply.messages.filter((message) => this.turnsCutOff.has(message.turnId)))
    }
    // A short turn can be over before anybody was told that it runs.
    const answered = this.replyExpected &&
      reply.messages.some((message) => !this.messagesBeforeTurn.has(message.id) && !this.turnsCutOff.has(message.turnId))
    if (reply.running || answered) {
      if (!this.turnUnderWay) {
        this.rememberMessages(before!)
        this.replyWasRead = false
      }
      this.turnUnderWay = true
      this.replyHasBegun()
      this.cancelTurnEndWatch()
    }
    this.reader.follow(reply.messages, this.options.readsAloud())
    if (!reply.running && this.turnUnderWay) {
      this.cancelTurnEndWatch()
      this.cancelTurnEndWatch = this.options.clock.after(TURN_END_SETTLES_MS, () => this.turnIsOver())
    }
    this.show()
  }

  /** The person switched reading aloud on or off. */
  readingAloudChanged(): void {
    if (!this.options.readsAloud()) this.reader.dropTheRest()
    this.show()
  }

  end(): void {
    if (this.ended) return
    this.ended = true
    for (const cancel of [
      this.cancelFalseAlarmWatch, this.cancelReadingRings, this.cancelReplyWatch, this.cancelTurnEndWatch, this.cancelQuietWatch,
    ]) cancel()
    this.utterance?.cancel()
    this.utterance = null
    this.microphone?.close()
    this.microphone = null
    this.reader.dropTheRest()
    this.options.speech.stop()
    this.options.listener.level(0)
    this.show()
  }

  private async start(): Promise<void> {
    this.options.listener.status('starting')
    // Still inside the click, which is when a phone lets a page speak.
    this.options.speech.unlock()
    try {
      const microphone = await this.options.openMicrophone({
        sound: (samples) => this.soundHeard(samples),
        lost: (problem) => {
          if (this.ended) return
          this.options.listener.problem(problem)
          this.end()
        },
      })
      if (this.ended) {
        microphone.close()
        return
      }
      this.microphone = microphone
    } catch (error) {
      if (this.ended) return
      this.options.listener.problem(messageOf(error))
      this.end()
      return
    }
    this.show()
    this.watchForQuiet()
    if (!this.utterance && !this.reader.isReading) this.openUtterance(this.recent.take())
  }

  // ---- What the microphone hears ----

  private soundHeard(samples: Int16Array): void {
    if (this.ended) return
    const loudness = loudnessOf(samples)
    if (this.reader.isReading || this.readingRings) {
      this.recent.add(samples)
      // The meter shows the person, and this is mostly the reading.
      this.options.listener.level(0)
      if (this.interruption.hear(samples)) this.personInterrupts(loudness)
      return
    }
    this.options.listener.level(meterLevelOf(loudness))
    if (this.utterance) {
      this.room.hear(loudness, millisecondsOfSamples(samples.length))
      this.utterance.addSound(samples)
      return
    }
    this.recent.add(samples)
    if (this.microphone && this.onset.hear(samples)) this.openUtterance(this.recent.take())
  }

  private personInterrupts(loudness: number): void {
    this.interruptedByLoudness = loudness
    this.interruptedReading = this.reader.recentlyRead
    this.reader.hold()
    this.cancelReadingRings()
    this.readingRings = false
    this.personSpeaks = true
    this.openUtterance(this.recent.take(SOUND_BEFORE_INTERRUPTION_MS))
    this.watchForFalseAlarm()
    this.show()
  }

  private watchForFalseAlarm(): void {
    this.cancelFalseAlarmWatch()
    this.cancelFalseAlarmWatch = this.options.clock.after(FALSE_ALARM_MS, () => this.nothingWasSaid())
  }

  /** What stopped the reading was no person speaking. */
  private nothingWasSaid(): void {
    this.cancelFalseAlarmWatch()
    this.personSpeaks = false
    if (this.interruptedByLoudness !== null) {
      this.interruption.wasOnlyEcho(this.interruptedByLoudness)
      this.interruptedByLoudness = null
    }
    this.reader.goOn()
    this.show()
  }

  // ---- What the server makes of it ----

  private openUtterance(earlierSound: Int16Array): void {
    const number = ++this.utterancesMade
    this.onset.reset()
    const isCurrent = () => this.utterance === utterance
    const utterance: VoiceUtterance = new VoiceUtterance({
      server: this.options.server,
      clock: this.options.clock,
      purpose: 'conversation',
      earlierSound: earlierSound.length > 0 ? earlierSound : undefined,
      listener: {
        hearing: (speech) => {
          if (this.ended || !isCurrent()) return
          this.failuresInARow = 0
          if (speech) {
            this.personSpeaks = true
            this.cancelFalseAlarmWatch()
            // A reply that begins while the person is speaking waits.
            this.reader.hold()
          } else {
            // The words are on their way. If none come, it was noise.
            this.watchForFalseAlarm()
          }
          this.show()
        },
        partialTranscript: (_index, text) => {
          if (!this.ended && isCurrent() && text.trim() !== '') this.options.listener.words(text.trim())
        },
        transcript: (_index, text) => this.thoughtHeard(text.trim(), number),
        problem: (message) => {
          if (!this.ended) this.options.listener.problem(message)
        },
        stopRequested: (reason) => {
          if (isCurrent()) this.utterance = null
          utterance.stop(reason)
          // It has run long or holds many pieces. Somebody is still speaking,
          // so the next one takes over in the same breath.
          if (!this.ended && this.personSpeaks && (reason === 'segment_limit' || reason === 'max_duration')) {
            this.openUtterance(this.recent.take())
          }
        },
        ended: (problem) => {
          const wasCurrent = isCurrent()
          if (wasCurrent) this.utterance = null
          if (this.ended) return
          if (problem !== null) this.utteranceFailed(problem)
          if (!this.ended && wasCurrent && this.personSpeaks) this.nothingWasSaid()
        },
      },
    })
    this.utterance = utterance
  }

  private utteranceFailed(problem: string): void {
    this.options.listener.problem(problem)
    if (++this.failuresInARow >= FAILURES_BEFORE_GIVING_UP) this.end()
  }

  private thoughtHeard(words: string, utteranceNumber: number): void {
    if (this.ended) return
    this.failuresInARow = 0
    const fromCurrent = utteranceNumber === this.utterancesMade
    if (words === '' || (this.interruptedByLoudness !== null && isEchoOf(words, this.interruptedReading))) {
      if (fromCurrent) this.nothingWasSaid()
      return
    }
    this.cancelFalseAlarmWatch()
    this.interruptedByLoudness = null
    this.personSpeaks = false
    this.options.listener.words(words)
    this.reader.dropTheRest()
    this.watchForQuiet()
    this.thoughtsToSend.push(words)
    void this.sendThoughts()
  }

  // ---- The chat ----

  private async sendThoughts(): Promise<void> {
    if (this.sending) return
    this.sending = true
    this.show()
    while (this.thoughtsToSend.length > 0 && !this.ended) {
      // What was said while the last one was on its way goes as one message.
      const words = this.thoughtsToSend.splice(0).join(' ')
      if (this.reply) {
        this.reader.ignore(this.reply.messages)
        if (this.reply.running) this.turnsCutOff = new Set(this.reply.messages.map((message) => message.turnId))
      }
      this.expectReply()
      let problem: string | null
      try {
        problem = await this.options.send(words)
      } catch (error) {
        problem = messageOf(error)
      }
      this.turnsCutOff.clear()
      if (problem !== null && !this.ended) {
        this.replyHasBegun()
        this.options.listener.problem(problem)
      }
    }
    this.sending = false
    this.show()
  }

  private expectReply(): void {
    this.replyExpected = true
    this.rememberMessages()
    this.cancelReplyWatch()
    this.cancelReplyWatch = this.options.clock.after(REPLY_BEGINS_WITHIN_MS, () => {
      this.replyExpected = false
      this.show()
    })
  }

  private replyHasBegun(): void {
    this.replyExpected = false
    this.cancelReplyWatch()
  }

  private rememberMessages(reply: ReplySnapshot | null = this.reply): void {
    this.messagesBeforeTurn = new Set(reply?.messages.map((message) => message.id))
  }

  private turnIsOver(): void {
    this.turnUnderWay = false
    this.replyHasBegun()
    this.watchForQuiet()
    this.reader.follow(this.reply!.messages.map((message) => ({ ...message, complete: true })), this.options.readsAloud())
    if (!this.sending && this.options.readsAloud()) {
      const newMessages = this.reply!.messages.filter((message) => !this.messagesBeforeTurn.has(message.id))
      if (this.reply!.waitsForPerson) this.reader.say('There is a question for you in the chat.')
      else if (!this.reader.readAnyOf(newMessages) && !this.personSpeaks) this.reader.say('It is done. The answer is in the chat.')
    }
    this.givePersonTheirTurn()
    this.show()
  }

  // ---- Reading aloud ----

  private readingBegan(): void {
    this.cancelReadingRings()
    this.readingRings = false
    this.replyWasRead = true
    this.interruption.readingStarted()
    this.recent.clear()
    // The microphone is about to hear the reading, which is nobody's words.
    this.utterance?.stop('reply_playing')
    this.utterance = null
    this.show()
  }

  private readingFellSilent(): void {
    if (this.ended) return
    this.watchForQuiet()
    this.cancelReadingRings()
    this.readingRings = true
    this.cancelReadingRings = this.options.clock.after(READING_ECHO_MS, () => {
      this.readingRings = false
      this.recent.clear()
      this.givePersonTheirTurn()
    })
    this.show()
  }

  /** Once the reply is read to its end, be ready for the quietest first word.
   *  Between two sentences of a reply still being written, a voice is noticed
   *  as at any other time. */
  private givePersonTheirTurn(): void {
    if (!this.microphone || this.utterance || this.turnUnderWay || this.sending) return
    if (this.reader.isReading || this.reader.hasMoreToRead || this.readingRings) return
    this.openUtterance(new Int16Array(0))
  }

  private watchForQuiet(): void {
    this.cancelQuietWatch()
    this.cancelQuietWatch = this.options.clock.after(QUIET_ENDS_TALK_MS, () => {
      if (this.turnUnderWay || this.reader.isReading || this.personSpeaks) {
        this.watchForQuiet()
        return
      }
      this.options.listener.problem('Talk ended after ten quiet minutes.')
      this.end()
    })
  }

  private show(): void {
    const status = this.currentStatus()
    if (status === this.shown) return
    this.shown = status
    this.options.listener.status(status)
  }

  private currentStatus(): TalkStatus {
    if (this.ended) return 'ended'
    if (!this.microphone) return 'starting'
    if (this.personSpeaks) return 'hearing'
    if (this.reader.isReading) return 'speaking'
    // A turn whose state says it is over, and whose reply has been read, is the
    // person's again at once, before it has been still long enough to be sure.
    const turnGoesOn = this.turnUnderWay && (this.reply!.running || !this.replyWasRead)
    if (this.sending || this.replyExpected || turnGoesOn) return 'thinking'
    return 'listening'
  }
}
