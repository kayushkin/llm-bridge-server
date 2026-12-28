/** Turns a piece of a reply's markdown into what a person reading it to
 *  somebody would say: no stars or pound signs, a link by its words, an
 *  address by its site, a file by its name, and a record's id in words or not
 *  at all. Answers '' for a piece with nothing to say. */
export function spokenText(markdown: string): string {
  let text = markdown
    // What stands at the start of a line and is not a word of it.
    .replace(/^\s*(?:>\s*)+/, '')
    .replace(/^\s*#{1,6}\s+/, '')
    .replace(/^\s*(?:[-*+]|\d+[.)])\s+/, '')
    .replace(/^\s*\[[ xX]\]\s+/, '')
  if (/^\s*(?:[-*_=]\s*){3,}$/.test(text)) return ''
  text = text
    .replace(/<!--.*?-->/g, '')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/<((?:https?:\/\/)[^>\s]+)>/g, '$1')
    .replace(/<\/?[a-zA-Z][^>]*>/g, '')
    .replace(/(`+)\s*(.*?)\s*\1/g, (_whole, _ticks: string, code: string) => spokenCode(code))
    .replace(/https?:\/\/[^\s)\]>"']+/g, spokenAddress)
  text = spokenIds(text)
  text = text
    .replace(/(\*\*|__)(?=\S)(.*?\S)\1/g, '$2')
    .replace(/(^|[^\p{L}\p{N}])([*_])(?=\S)(.*?\S)\2(?![\p{L}\p{N}])/gu, '$1$3')
    .replace(/~~(.*?)~~/g, '$1')
    // A mark whose partner is in another sentence.
    .replace(/\*\*|~~|`/g, '')
    .replace(/(^|\s)[*_](?=\S)|(\S)[*_](?=\s|$)/g, '$1$2')
    .replace(/\\([\\`*_{}[\]()#+\-.!|~>])/g, '$1')
  text = spokenPaths(text)
  text = text
    .replace(/\s*(?:→|⇒|->|=>)\s*/g, ' to ')
    .replace(/\s*(?:←|<-)\s*/g, ' from ')
    .replace(/≈|~(?=\d)/g, 'about ')
    .replace(/≤/g, ' at most ').replace(/≥/g, ' at least ').replace(/×/g, ' times ')
    .replace(/\s+[·•|]\s+/g, ', ')
    .replace(/\s+—\s+|—/g, ', ')
    .replace(/[\p{Extended_Pictographic}\u{FE0F}\u{200D}\u{20E3}\u{1F1E6}-\u{1F1FF}\u{1F3FB}-\u{1F3FF}]/gu, '')
    // What dropping an id or a picture leaves behind.
    .replace(/\(\s*[,;]?\s*\)|\[\s*\]/g, '')
    .replace(/\s+([,.;:!?])/g, '$1')
    .replace(/([,;:])(?:\s*[,;:])+/g, '$1')
    .replace(/\s+/g, ' ')
    .trim()
    .replace(/^[,;:.\s]+/, '')
  return /[\p{L}\p{N}]/u.test(text) ? text : ''
}

const UUID = /\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi

/** Record ids as a person would say them: `scheduler_job_000076` is "scheduler
 *  job 76", a session or a file is not worth its digits, and a uuid is nothing
 *  anyone can say. */
function spokenIds(text: string): string {
  return text
    // The server a record is on: `prediction_000012@server_01JD…`.
    .replace(/@server_[0-9A-Z]+\b/g, '')
    .replace(/\brepo:([\w.-]*\w)/g, (_whole, name: string) => spokenName(name))
    .replace(/\b([\w.-]*\w)@[0-9a-f]{7,40}\b/g, (_whole, name: string) => `a commit in ${spokenName(name)}`)
    .replace(/\b(?:br_\d+(?:_[\w-]+)?|br_[\w-]+|(?:herald|autoworker)-[\w-]*\w)\b/g, 'that session')
    .replace(/\bsession_action_\d+\b/g, 'the button')
    .replace(/\bfile_[\w-]*\d[\w-]*\b/g, 'the file')
    .replace(/\b([a-z]+(?:_[a-z]+)*)_0*(\d+)\b/g, (whole, kind: string, digits: string) =>
      /_\d{6,}$/.test(whole) ? `${kind.replaceAll('_', ' ')} ${digits}` : whole)
    .replace(UUID, '')
    // A bare commit: hex with both a letter and a digit in it.
    .replace(/\b(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{7,40}\b/g, 'that commit')
}

function spokenCode(code: string): string {
  // Long code in a line of prose is still code.
  return code.length > 60 && !/^[~.\w-]*(?:\/[\w.@-]+)+\/?$/.test(code) ? 'the code shown' : code.replace(/\(\)$/, '')
}

function spokenAddress(address: string): string {
  const trailing = /[.,;:!?]+$/.exec(address)?.[0] ?? ''
  try {
    return new URL(address.slice(0, address.length - trailing.length)).hostname.replace(/^www\./, '') + trailing
  } catch {
    return `a link${trailing}`
  }
}

/** A path is said by its last part, and a file's name by its words. */
function spokenPaths(text: string): string {
  return text
    .replace(/(^|[\s("'])((?:~|\.{1,2})?(?:\/[\w.@+-]+){2,}\/?|~\/[\w.@+-]+\/?|[\w.@+-]+(?:\/[\w.@+-]+){2,}\/?)/g, (_whole, before: string, path: string) => {
      const stop = /[.]+$/.exec(path)?.[0] ?? ''
      const parts = path.slice(0, path.length - stop.length).split('/').filter((part) => part !== '')
      return before + parts[parts.length - 1]! + stop
    })
    .replace(/\b[\w-]+(?:_[\w-]+)+\b/g, (name) => name.replaceAll('_', ' '))
}

function spokenName(name: string): string {
  return name.replace(/[-_]+/g, ' ')
}

/** The words of a text, for comparing what was heard with what was read out. */
export function wordsOf(text: string): string[] {
  return text.toLowerCase().normalize('NFKD').match(/[\p{L}\p{N}]+(?:['’][\p{L}]+)?/gu) ?? []
}

/** The fewest words that can be told from a coincidence. */
const FEWEST_ECHO_WORDS = 4

/** Whether what the microphone heard is the reading voice's own words: at least
 *  four words, nearly all of them in the order they were read out. A person's
 *  "yes, the second one" is short, so it is never taken for an echo. */
export function isEchoOf(heard: string, readOut: string): boolean {
  const heardWords = wordsOf(heard)
  if (heardWords.length < FEWEST_ECHO_WORDS) return false
  return longestCommonOrder(heardWords, wordsOf(readOut)) >= Math.ceil(heardWords.length * 0.8)
}

function longestCommonOrder(first: string[], second: string[]): number {
  let previous = new Array<number>(second.length + 1).fill(0)
  for (const word of first) {
    const current = [0]
    for (let index = 0; index < second.length; index++) {
      current.push(word === second[index] ? previous[index]! + 1 : Math.max(previous[index + 1]!, current[index]!))
    }
    previous = current
  }
  return previous[second.length]!
}
