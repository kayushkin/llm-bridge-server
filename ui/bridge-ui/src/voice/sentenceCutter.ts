/** Cuts a reply into sentences while it is still being written, so the first
 *  one can be read aloud before the second exists.
 *
 *  It works on the markdown as written, line by line, because what must not be
 *  read (a code block, a table) is a matter of lines, and gives back pieces of
 *  markdown. `spokenText` turns a piece into what a person would say. */

/** Words whose full stop does not end a sentence. */
const ABBREVIATIONS = new Set([
  'e.g', 'i.e', 'etc', 'vs', 'cf', 'mr', 'mrs', 'ms', 'dr', 'prof', 'st', 'fig', 'approx', 'min', 'max',
  'jan', 'feb', 'mar', 'apr', 'jun', 'jul', 'aug', 'sep', 'sept', 'oct', 'nov', 'dec', 'a.m', 'p.m', 'u.s', 'inc', 'ltd',
])

/** A sentence this long is cut at a comma, or at any space past the second
 *  number: some browsers stop reading by themselves after 15 seconds, and a
 *  long sentence is slow to start and slow to stop. */
const LONG_SENTENCE = 160
const LONGEST_SENTENCE = 220

const FENCE = /^\s{0,3}(?:>\s*)*(`{3,}|~{3,})/

export class SentenceCutter {
  /** How much of the text has been given out or skipped. */
  private taken = 0
  private openFence: string | null = null
  /** Whether anything unreadable was skipped: code, or a table. */
  private skipped = false

  get skippedCodeOrTable(): boolean {
    return this.skipped
  }

  /** The sentences finished since the last call. `text` is the whole message
   *  so far; `complete` says no more of it is coming. */
  read(text: string, complete: boolean): string[] {
    const sentences: string[] = []
    for (;;) {
      const lineEnd = text.indexOf('\n', this.taken)
      const line = text.slice(this.taken, lineEnd === -1 ? text.length : lineEnd)
      const lineIsWhole = lineEnd !== -1 || complete
      if (this.taken >= text.length) return sentences
      if (this.openFence !== null) {
        if (!lineIsWhole) return sentences
        if (closesFence(line, this.openFence)) this.openFence = null
        this.taken = lineEnd === -1 ? text.length : lineEnd + 1
        continue
      }
      const atLineStart = this.taken === 0 || text[this.taken - 1] === '\n'
      if (atLineStart) {
        const fence = FENCE.exec(line)?.[1]
        if (fence !== undefined) {
          if (!lineIsWhole) return sentences
          this.openFence = fence
          this.skipped = true
          this.taken = lineEnd === -1 ? text.length : lineEnd + 1
          continue
        }
        // A line that may yet turn out to be a fence or a table row.
        if (!lineIsWhole && /^\s*(?:>\s*)*(?:`{0,2}|~{0,2}|\|.*)$/.test(line)) return sentences
        if (/^\s*(?:>\s*)*\|/.test(line)) {
          this.skipped = true
          this.taken = lineEnd === -1 ? text.length : lineEnd + 1
          continue
        }
      }
      const end = sentenceEnd(line, lineIsWhole)
      if (end === null) {
        if (!lineIsWhole) return sentences
        addSentence(sentences, line)
        this.taken = lineEnd === -1 ? text.length : lineEnd + 1
        continue
      }
      addSentence(sentences, line.slice(0, end))
      this.taken += end
    }
  }
}

function addSentence(sentences: string[], sentence: string): void {
  if (sentence.trim() !== '') sentences.push(sentence.trim())
}

function closesFence(line: string, fence: string): boolean {
  const closing = /^\s{0,3}(?:>\s*)*(`{3,}|~{3,})\s*$/.exec(line)?.[1]
  return closing !== undefined && closing[0] === fence[0] && closing.length >= fence.length
}

/** Where the first sentence of `line` ends, or null when it has not. */
function sentenceEnd(line: string, lineIsWhole: boolean): number | null {
  const inside = codeAndLinkRanges(line)
  const openSpan = lineIsWhole ? line.length : startOfOpenSpan(line, inside)
  const marks = /[.!?…]+["'”’)\]*_]*(?=\s|$)/g
  for (let match = marks.exec(line); match !== null; match = marks.exec(line)) {
    const end = match.index + match[0].length
    // The stop is the last thing written. More may follow it: "3." then "5".
    if (end === line.length && !lineIsWhole) break
    // Inside code or a link whose end is not written yet.
    if (match.index > openSpan) break
    if (inside.some(([from, to]) => match!.index >= from && match!.index < to)) continue
    if (match[0].startsWith('.') && !match[0].startsWith('..')) {
      // "J." is an initial or an end, and the next word says which.
      if (!lineIsWhole && line.length < end + 3 && /(?:^|[^\p{L}])\p{Lu}$/u.test(line.slice(0, match.index))) break
      if (!stopEndsSentence(line, match.index)) continue
    }
    return cutLongSentence(line.slice(0, end)) ?? end
  }
  return cutLongSentence(line)
}

/** False for the stop of an abbreviation, of one initial, and of a list's number. */
function stopEndsSentence(line: string, stopAt: number): boolean {
  const before = line.slice(0, stopAt)
  if (/^\s*(?:>\s*)*\d+$/.test(before)) return false
  const word = /([\p{L}.]+)$/u.exec(before)?.[1]?.toLowerCase()
  if (word === undefined) return true
  if (ABBREVIATIONS.has(word)) return false
  // "J. Smith". Two sentences read as one, after "plan B.", do no harm.
  return !(word.length === 1 && /^\s+\p{Lu}\p{Ll}/u.test(line.slice(stopAt + 1)) && /\p{Lu}$/u.test(before) && word !== 'i')
}

function cutLongSentence(sentence: string): number | null {
  if (sentence.length <= LONG_SENTENCE) return null
  const inside = codeAndLinkRanges(sentence)
  const free = (index: number) => !inside.some(([from, to]) => index >= from && index < to)
  const clause = /[,;:](?=\s)|\s[–—-](?=\s)/g
  let lastClause: number | null = null
  for (let match = clause.exec(sentence); match !== null; match = clause.exec(sentence)) {
    const end = match.index + match[0].length
    if (end > LONGEST_SENTENCE) break
    if (end >= 40 && free(match.index)) lastClause = end
  }
  if (lastClause !== null) return lastClause
  if (sentence.length <= LONGEST_SENTENCE) return null
  for (let index = LONGEST_SENTENCE; index > 0; index--) {
    if (sentence[index] === ' ' && free(index)) return index
  }
  // One word with no space in it: an address. It stays whole.
  return null
}

/** Where a code span or a bracket begins that has not been closed yet, or the
 *  end of the line. */
function startOfOpenSpan(line: string, closed: Array<[number, number]>): number {
  for (const match of line.matchAll(/[`[]/g)) {
    if (!closed.some(([from, to]) => match.index >= from && match.index < to)) return match.index
  }
  return line.length
}

/** Where code spans, brackets, links and addresses are: a stop inside one ends
 *  nothing. */
function codeAndLinkRanges(line: string): Array<[number, number]> {
  const ranges: Array<[number, number]> = []
  for (const match of line.matchAll(/(`+)[^`]*\1|!?\[[^\]]*\](?:\([^)]*\))?|https?:\/\/\S+/g)) {
    const text = match[0]
    // An address's last stop belongs to the sentence.
    const length = text.startsWith('http') ? text.replace(/[.!?,;:)\]"']+$/, '').length : text.length
    ranges.push([match.index, match.index + length])
  }
  return ranges
}
