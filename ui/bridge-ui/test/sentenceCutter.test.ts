import { describe, expect, it } from 'vitest'
import { SentenceCutter } from '../src/voice/sentenceCutter'

/** What comes out when the text arrives one character at a time, as it does
 *  from a model. */
function cutWhileWritten(text: string): string[] {
  const cutter = new SentenceCutter()
  const sentences: string[] = []
  for (let length = 1; length <= text.length; length++) sentences.push(...cutter.read(text.slice(0, length), false))
  return [...sentences, ...cutter.read(text, true)]
}

const cutWhole = (text: string) => new SentenceCutter().read(text, true)

describe('SentenceCutter', () => {
  it('gives a sentence out as soon as the next word begins', () => {
    const cutter = new SentenceCutter()
    expect(cutter.read('It is sunny.', false)).toEqual([])
    expect(cutter.read('It is sunny. ', false)).toEqual(['It is sunny.'])
    expect(cutter.read('It is sunny. Take a hat', false)).toEqual([])
    expect(cutter.read('It is sunny. Take a hat', true)).toEqual(['Take a hat'])
    expect(cutter.read('It is sunny. Take a hat', true)).toEqual([])
  })

  it.each([
    ['stops that end nothing', 'Version 3.5 is out, e.g. for Dr. Smith. See J. Smith vs. Jones at example.com for more. Done.',
      ['Version 3.5 is out, e.g. for Dr. Smith.', 'See J. Smith vs. Jones at example.com for more.', 'Done.']],
    ['quotes, brackets and bold after the stop', 'He said "go." Then (he left.) **It was late.** What now?!',
      ['He said "go."', 'Then (he left.)', '**It was late.**', 'What now?!']],
    ['a list, one item at a time', 'Two things:\n1. First, eat\n2. Then sleep. Well.\n- And rest',
      ['Two things:', '1. First, eat', '2. Then sleep.', 'Well.', '- And rest']],
    ['a stop inside code or a link', 'Run `npm test. now` first. See [a. b](https://example.com/a.b) today.',
      ['Run `npm test. now` first.', 'See [a. b](https://example.com/a.b) today.']],
    ['an address at the end of a sentence', 'Look at https://example.com/a. Then go.', ['Look at https://example.com/a.', 'Then go.']],
    ['a letter that is a word', 'So do I. He left. Vitamin C! Yes.', ['So do I.', 'He left.', 'Vitamin C!', 'Yes.']],
  ])('cuts right around %s', (_name, text, sentences) => {
    expect(cutWhole(text)).toEqual(sentences)
    expect(cutWhileWritten(text)).toEqual(sentences)
  })

  it('leaves out code blocks and tables, and says it did', () => {
    const text = 'Here it is.\n\n```go\nfmt.Println("hi. there.")\n```\nThat prints.\n\n| a | b |\n|---|---|\n| 1. x | 2 |\n\nDone.'
    expect(cutWhole(text)).toEqual(['Here it is.', 'That prints.', 'Done.'])
    expect(cutWhileWritten(text)).toEqual(['Here it is.', 'That prints.', 'Done.'])
    const cutter = new SentenceCutter()
    cutter.read(text, true)
    expect(cutter.skippedCodeOrTable).toBe(true)
  })

  it('stays silent in a block that is still open, and in a longer fence that holds a shorter one', () => {
    expect(cutWhileWritten('Look:\n```\nnever. read. this')).toEqual(['Look:'])
    expect(cutWhileWritten('````md\n```\nno.\n```\n````\nYes.')).toEqual(['Yes.'])
  })

  it('cuts a long sentence at a comma, so it starts soon and can be stopped', () => {
    const clause = 'the first part of this goes on for a good while without saying very much at all'
    const text = `${clause}, ${clause}, ${clause}, and then it ends.`
    const pieces = cutWhole(text)
    expect(pieces.join(' ')).toBe(text)
    expect(pieces.length).toBeGreaterThan(1)
    for (const piece of pieces) expect(piece.length).toBeLessThanOrEqual(220)
    expect(pieces[0]!.endsWith(',')).toBe(true)
  })

  it('cuts one with no comma between two words', () => {
    const pieces = cutWhole(`${'word '.repeat(120)}end.`)
    for (const piece of pieces) expect(piece.length).toBeLessThanOrEqual(220)
    expect(pieces.join(' ')).toBe(`${'word '.repeat(120)}end.`)
  })
})
