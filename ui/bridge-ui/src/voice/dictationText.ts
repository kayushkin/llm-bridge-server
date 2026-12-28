/** Dictated words in a text box the person may type in at the same time.
 *
 *  Each piece of speech owns a stretch of the text. While it is being spoken
 *  its words change ("what's the weath" → "what's the weather"), and only that
 *  stretch is written again; everything typed before, after or between stays.
 *  When the person edits inside a stretch it is theirs: what they wrote stands,
 *  and later words for that piece are added behind it. */
interface DictatedPiece {
  key: string
  /** The stretch of the text it owns, leading space included. */
  start: number
  end: number
  /** The words last written there, as heard. */
  heard: string
  /** How many of the heard words the person has taken over. */
  wordsTakenOver: number
}

export interface TextWithCaret {
  text: string
  /** Where the selection starts and ends. */
  selectionStart: number
  selectionEnd: number
}

export class DictationText {
  private readonly pieces: DictatedPiece[] = []
  private text: string
  /** Where the next piece goes: where the caret was when dictation began, then
   *  behind the last piece. */
  private insertAt: number

  constructor(text: string, caret: number) {
    this.text = text
    this.insertAt = Math.max(0, Math.min(text.length, caret))
  }

  /** Where the last dictated words end, for the caret. */
  get endOfDictation(): number {
    return this.insertAt
  }

  /** The person changed the box. Stretches move with the text around them. */
  textEdited(text: string, caret: number): void {
    if (text === this.text) return
    const change = changeBetween(this.text, text, caret)
    this.text = text
    for (const piece of this.pieces) {
      if (change.end <= piece.start && !(change.start === change.end && change.start === piece.start && change.inserted === 0)) {
        piece.start += change.shift
        piece.end += change.shift
      } else if (change.start < piece.end) {
        piece.wordsTakenOver = wordCount(piece.heard)
        piece.start = Math.min(piece.start, change.start)
        piece.end = Math.max(piece.start, Math.max(piece.end, change.end) + change.shift)
      }
    }
    if (change.end <= this.insertAt) this.insertAt += change.shift
    else if (change.start < this.insertAt) this.insertAt = change.start + change.inserted
  }

  /** Words came for a piece. Answers the new text, with the caret kept on the
   *  same character it was on; a caret at the end of the dictated words stays
   *  at their end. */
  wordsHeard(key: string, words: string, before: Pick<TextWithCaret, 'selectionStart' | 'selectionEnd'>): TextWithCaret {
    let piece = this.pieces.find((each) => each.key === key)
    const heard = words.trim().replace(/\s+/g, ' ')
    if (!piece) {
      if (heard === '') return this.unchanged(before)
      piece = { key, start: this.insertAt, end: this.insertAt, heard: '', wordsTakenOver: 0 }
      this.pieces.push(piece)
    }
    let from = piece.start
    let written: string
    if (piece.wordsTakenOver > 0) {
      const more = heard.split(' ').slice(piece.wordsTakenOver).join(' ')
      if (more === '') return this.unchanged(before)
      piece.wordsTakenOver = wordCount(heard)
      from = piece.end
      written = this.spaced(from, from, more)
    } else {
      written = heard === '' ? '' : this.spaced(piece.start, piece.end, heard)
    }
    const to = piece.end
    piece.heard = heard
    const shift = from + written.length - to
    const wasAtEnd = this.insertAt === to
    this.text = this.text.slice(0, from) + written + this.text.slice(to)
    piece.end = from + written.length
    for (const other of this.pieces) {
      if (other !== piece && other.start >= to) {
        other.start += shift
        other.end += shift
      }
    }
    if (this.insertAt >= to) this.insertAt = wasAtEnd ? piece.end : this.insertAt + shift
    const moved = (caret: number) =>
      caret >= to ? caret + shift : caret <= from ? caret : Math.min(caret, from + written.length)
    // A caret in front of the first word heard is where the person clicked to
    // dictate, so it follows the words. An empty selection only.
    const follows = before.selectionStart === before.selectionEnd && before.selectionEnd === to
    return follows
      ? { text: this.text, selectionStart: from + written.length, selectionEnd: from + written.length }
      : { text: this.text, selectionStart: moved(before.selectionStart), selectionEnd: moved(before.selectionEnd) }
  }

  private unchanged({ selectionStart, selectionEnd }: Pick<TextWithCaret, 'selectionStart' | 'selectionEnd'>): TextWithCaret {
    return { text: this.text, selectionStart, selectionEnd }
  }

  /** The words with a space where they would otherwise touch another word. */
  private spaced(from: number, to: number, words: string): string {
    const before = this.text[from - 1]
    const after = this.text[to]
    const leading = before === undefined || /[\s([{"“‘/]/.test(before) || /^[,.;:!?)\]}…]/.test(words) ? '' : ' '
    const trailing = after === undefined || /[\s,.;:!?)\]}"”’…]/.test(after) ? '' : ' '
    return leading + words + trailing
  }
}

function wordCount(words: string): number {
  return words === '' ? 0 : words.split(' ').length
}

/** The one stretch in which two texts differ. When several places would do (a
 *  letter typed beside its twin), the caret says which. */
function changeBetween(before: string, after: string, caretAfter: number): { start: number; end: number; inserted: number; shift: number } {
  const shift = after.length - before.length
  const shorter = Math.min(before.length, after.length)
  let same = 0
  while (same < shorter && before[same] === after[same]) same++
  let start = Math.min(same, Math.max(0, caretAfter - Math.max(0, shift)))
  let tail = 0
  while (tail < shorter - start && before[before.length - 1 - tail] === after[after.length - 1 - tail]) tail++
  start = Math.min(start, before.length - tail)
  const end = before.length - tail
  return { start, end, inserted: end - start + shift, shift }
}
