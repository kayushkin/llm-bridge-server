import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'

// An element that a `:has()` rule asks about makes the browser style again whatever is
// inside it when anything in it changes. On one that holds the transcript, that is the
// whole page for every row drawn and every word streamed.

const ROOT = join(import.meta.dirname, '..')

/** What the transcript sits in, outermost first. */
const HOLDS_THE_TRANSCRIPT = [
  ':root', 'html', 'body', '#root',
  '.bridge-layout', '.bridge-content',
  '.bc-container', '.bc-main', '.bc-workspaces', '.bc-workspace',
  '.bc-turns-pane', '.bc-turns-body', '.bc-turns-rows',
]

/** These name nothing in particular, so they are asked of what holds the transcript too. */
const ANY_CONTAINER = ['', '*', 'div', 'main', 'section']

/** The last compound selector before each `:has(`, as written: `.a .b:not(:has(…))` is
 *  asked of `.b`. */
function askedOf(css: string): string[] {
  const withoutComments = css.replace(/\/\*[\s\S]*?\*\//g, '')
  return [...withoutComments.matchAll(/([^\s,{}>+~]*):has\(/g)].map(([, compound]) =>
    compound!.replace(/(:not|:is|:where|:global)\($/, ''),
  )
}

function holdsTheTranscript(compound: string): boolean {
  const names = compound.match(/[.#:]?[\w-]+/g) ?? []
  return ANY_CONTAINER.includes(compound) || names.some((name) => HOLDS_THE_TRANSCRIPT.includes(name))
}

const styleSheets = [
  'styles.css',
  'theme.css',
  'zine.css',
  ...readdirSync(join(ROOT, 'src'), { recursive: true, encoding: 'utf8' })
    .filter((path) => path.endsWith('.css'))
    .map((path) => join('src', path)),
]

describe(':has() in the style sheets', () => {
  it('finds what each one is asked of', () => {
    expect(askedOf('.a .bc-workspace:has(.x) .b, .c:not(:has(> .d)) {} /* .e:has(.f) */')).toEqual(['.bc-workspace', '.c'])
    expect(holdsTheTranscript('.bc-workspace')).toBe(true)
    expect(holdsTheTranscript('.bc-workspace-row')).toBe(false)
    expect(holdsTheTranscript('div')).toBe(true)
    expect(holdsTheTranscript('div.bc-session-item')).toBe(false)
  })

  it.each(styleSheets)('is never asked of an element that holds the transcript: %s', (path) => {
    expect(askedOf(readFileSync(join(ROOT, path), 'utf8')).filter(holdsTheTranscript)).toEqual([])
  })
})
