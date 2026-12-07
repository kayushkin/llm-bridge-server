import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ReferenceChipRun } from '../src/components/chat/ReferenceChipRun'
import { referenceChipRunMembers, referenceChipRunSummary, type ReferenceChipReport } from '../src/referenceChipRuns'

// A comma-separated run of ids of one type folds into its first chip and
// "+N more" (sheet 6). chat-core decides which runs fold; these hold what the
// count says and what the folded run draws. A real browser clicks the count
// in dash's e2e suite.

const fine = (refId: string): ReferenceChipReport => ({ refId, state: null, appearance: 'record' })
const notLive = (refId: string): ReferenceChipReport => ({
  refId,
  state: { word: 'not live', tone: 'warning' },
  appearance: 'record',
})
const failed = (refId: string): ReferenceChipReport => ({
  refId,
  state: { word: 'failed', tone: 'error' },
  appearance: 'record',
})

describe('the members of a run', () => {
  it('reads chat-core’s references property', () => {
    expect(
      referenceChipRunMembers(JSON.stringify([{ refId: 'br_1' }, { refId: 'br_2', serverId: 'server_01JD' }])),
    ).toEqual([{ refId: 'br_1' }, { refId: 'br_2', serverId: 'server_01JD' }])
  })

  it('refuses anything else, so the run is drawn as written', () => {
    for (const bad of [undefined, 3, '', 'not json', '{}', '[1]', '[{"refId":""}]', '[{"refId":"x","serverId":7}]']) {
      expect(referenceChipRunMembers(bad)).toBeNull()
    }
  })
})

describe('what "+N more" says about the chips it hides', () => {
  it('says nothing until every hidden chip has drawn', () => {
    expect(referenceChipRunSummary([notLive('a'), undefined])).toBeNull()
  })

  it('says nothing when nothing is wrong, as a single chip does', () => {
    expect(referenceChipRunSummary([fine('a'), fine('b')])).toBeNull()
    // A done todo is struck through but fine; a record on another server is
    // muted but not in trouble.
    expect(
      referenceChipRunSummary([
        { refId: 'a', state: null, appearance: 'finished' },
        { refId: 'b', state: null, appearance: 'unreachable' },
      ]),
    ).toBeNull()
  })

  it('says "none live" when every hidden commit is not live', () => {
    expect(referenceChipRunSummary([notLive('a'), notLive('b'), notLive('c')])).toEqual({ text: 'none live', tone: 'warning' })
  })

  it('counts each word otherwise, in the order the chips first say it, colored by the loudest', () => {
    expect(referenceChipRunSummary([notLive('a'), fine('b'), notLive('c')])).toEqual({ text: '2 not live', tone: 'warning' })
    expect(referenceChipRunSummary([notLive('a'), failed('b'), failed('c')])).toEqual({
      text: '1 not live · 2 failed',
      tone: 'error',
    })
  })

  it('counts a chip that could not draw its record by its note', () => {
    expect(
      referenceChipRunSummary([
        { refId: 'a', state: null, appearance: 'failed', note: 'couldn’t load' },
        { refId: 'b', state: null, appearance: 'unreachable', note: 'no access' },
        { refId: 'c', state: null, appearance: 'unreachable', note: 'no access' },
      ]),
    ).toEqual({ text: '1 couldn’t load · 2 no access', tone: 'error' })
  })
})

describe('the folded run', () => {
  const chip = (refId: string) => createElement('span', { key: refId, className: 'test-chip' }, refId)
  const run = (references: unknown, children: unknown[]) =>
    renderToStaticMarkup(createElement(ReferenceChipRun, { kind: 'session', references: references as string }, ...(children as [])))

  const threeMembers = JSON.stringify([{ refId: 'br_1' }, { refId: 'br_2' }, { refId: 'br_3' }])

  it('shows the first chip and the count, and keeps the rest as written but hidden', () => {
    const html = run(threeMembers, [chip('br_1'), ', ', chip('br_2'), ', ', chip('br_3')])
    expect(html).toBe(
      '<span class="ref-chip-run" data-ref-run-kind="session">' +
        '<span class="test-chip">br_1</span>' +
        '<span class="ref-chip-run-rest" hidden="">, <span class="test-chip">br_2</span>, <span class="test-chip">br_3</span></span>' +
        '<button type="button" class="ref-chip-run-toggle ref-chip-run-more" aria-expanded="false" aria-label="Show 2 more sessions">+2 more</button>' +
        '</span>',
    )
  })

  it('draws the run as written when its members cannot be read or do not match its chips', () => {
    const asWritten = '<span class="test-chip">br_1</span>, <span class="test-chip">br_2</span>'
    expect(run('not json', [chip('br_1'), ', ', chip('br_2')])).toBe(asWritten)
    expect(run(threeMembers, [chip('br_1'), ', ', chip('br_2')])).toBe(asWritten)
  })
})
