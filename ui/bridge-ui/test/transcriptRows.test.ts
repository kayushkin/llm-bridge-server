import { describe, expect, it } from 'vitest'
import type { Entry } from '@kayushkin/chat-core'
import { buildTurnItems } from '../src/components/chat/TurnList'
import { adjacentNarrationGroups, harnessOfSpans, itemsSinceLastAnswer, placeUserAttachments, transcriptRows, type RenderItem, type TranscriptRow } from '../src/transcriptRows'
import { messageWithAttachedFiles } from '../src/sessionFileAttachments'

const user = (key: string): RenderItem => ({
  kind: 'user', key, ts: '2026-01-01T10:00:00Z', text: 'a question', entryIds: [key], actor: 'Priya Raman',
})
const assistant = (key: string, prose = 'an answer'): RenderItem => ({
  kind: 'assistant', key, ts: '2026-01-01T10:00:05Z', prose, narration: '', thinking: '', errors: [], entryIds: [key],
})
const notification = (key: string): RenderItem => ({
  kind: 'notification', key, ts: '2026-01-01T10:05:00Z', text: '<task-notification>done</task-notification>',
})
const file = (key: string, sharedByAgent: boolean): RenderItem => ({
  kind: 'file',
  key,
  ts: '2026-01-01T10:00:09Z',
  file: {
    file_id: `file_${key}`,
    session_id: 'br_1',
    filename: 'picture.png',
    media_type: 'image/png',
    size_bytes: 10,
    shared_by: sharedByAgent ? 'agent' : 'user',
    created_at: '2026-01-01T10:00:09Z',
  } as Extract<RenderItem, { kind: 'file' }>['file'],
  sharedByAgent,
  actor: 'Priya Raman',
})

const conversationRestored = (key: string): RenderItem => ({
  kind: 'conversationRestored',
  key,
  ts: '2026-01-01T10:00:01Z',
  text: 'Restored this conversation from its archive of 2026-01-01.',
})

const keysOf = (rows: TranscriptRow[]) => rows.map((row) => row.key)
const spanItemKeys = (row: TranscriptRow | undefined) =>
  row?.kind === 'span' ? row.segments.map((segment) => segment.items.map((item) => item.key)) : null

describe('buildTurnItems', () => {
  const streamedText = (id: string, text: string, messagePhase?: string): Entry => ({
    id, eventId: 1, text, messageId: `msg_${id}`, messagePhase, turnId: 'turn_1',
    ts: '2026-01-01T10:00:05Z', kind: 'text', eventType: 'stream',
    role: 'assistant', source: 'harness', primary: true, duplicate: false,
  })

  it('keeps commentary in Narration when tools and the answer have their own ids', () => {
    const entries: Record<string, Entry> = {
      a: streamedText('a', 'Checking.', 'commentary'),
      tool: { ...streamedText('tool', ''), kind: 'tool_call', eventType: 'tool_call' },
      b: streamedText('b', 'Testing.', 'commentary'),
      c: { ...streamedText('c', 'It works.'), kind: 'result', eventType: 'result' },
    }
    expect(buildTurnItems(entries, Object.keys(entries))).toMatchObject([
      { narration: 'Checking.\n\nTesting.', narrationCount: 2, prose: 'It works.', thinking: '' },
    ])
  })

  it('shows the reported phase while streaming and after a pause', () => {
    const a = streamedText('a', 'Checking.', 'commentary')
    const b = streamedText('b', 'Answer.', 'final_answer')
    for (const live of [true, false]) {
      expect(buildTurnItems({ a }, ['a'], live)).toMatchObject([{ narration: a.text, prose: '' }])
      expect(buildTurnItems({ a, b }, ['a', 'b'], live)).toMatchObject([{ narration: a.text, prose: b.text }])
    }
  })

  it('keeps prose and errors between updates in the same turn', () => {
    for (const kind of ['result', 'error'] as const) {
      const entries = {
        a: streamedText('a', 'First', 'commentary'),
        b: { ...streamedText('b', 'Message'), kind, eventType: kind },
        c: streamedText('c', 'Second', 'commentary'),
      }
      const items = buildTurnItems(entries, Object.keys(entries))
      const groups = adjacentNarrationGroups([{ items, notification: null, turnId: 'one', ts: entries.a.ts }])
      expect([...groups.values()].map(group => group.text)).toEqual(['First', 'Second'])
    }
  })

  it('still promotes a message without a phase or result after streaming stops', () => {
    const a = streamedText('a', 'Answer.')
    expect(buildTurnItems({ a }, ['a'], true)).toMatchObject([{ narration: a.text, prose: '' }])
    expect(buildTurnItems({ a }, ['a'])).toMatchObject([{ narration: '', prose: a.text }])
  })

  it('keeps spacing within streamed reasoning and separates different messages', () => {
    const entries: Record<string, Entry> = {}
    for (const [eventId, text] of ['Check', ' the', ' out', 'put', '.\nNext line.', 'Done.'].entries()) {
      const id = `e_${eventId}`
      entries[id] = {
        id, eventId, text, messageId: eventId < 5 ? 'msg_a' : 'msg_b', turnId: 'turn_1',
        ts: '2026-01-01T10:00:05Z', kind: 'thinking', eventType: 'thinking',
        role: 'assistant', source: 'harness', primary: true, duplicate: false,
      }
    }
    expect(buildTurnItems(entries, Object.keys(entries), true)).toMatchObject([
      { thinking: 'Check the output.\nNext line.\n\nDone.', prose: '', narration: '' },
    ])
  })

  /** One message per step, each with a tool call, as Claude Code sends them: reasoning
   *  text ends with a blank line of its own, narration does not. */
  const workingSteps = (steps: ['thinking' | 'text' | 'result', string][]) => {
    const entries: Record<string, Entry> = {}
    for (const [index, [kind, text]] of steps.entries()) {
      const id = `step_${index}`
      entries[id] = { ...streamedText(id, text), kind, eventType: kind === 'result' ? 'result' : 'block' }
      if (kind !== 'result') {
        entries[`${id}_tool`] = { ...streamedText(`${id}_tool`, ''), messageId: `msg_${id}`, kind: 'tool_call', eventType: 'tool_call' }
      }
    }
    return buildTurnItems(entries, Object.keys(entries))
  }

  it('puts one blank line between steps whose text ends in blank lines', () => {
    expect(workingSteps([['thinking', 'Read the log.\n\n'], ['thinking', '\n\n'], ['thinking', 'Found it.\n\n']])).toMatchObject([
      { thinking: 'Read the log.\n\nFound it.', narration: '', prose: '' },
    ])
    expect(workingSteps([['text', 'Checking.\n\n'], ['text', 'Testing.\n']])).toMatchObject([
      { narration: 'Checking.\n\nTesting.', narrationCount: 2 },
    ])
    expect(workingSteps([['thinking', '\n\n']])).toEqual([])
  })

  it('starts a new block for reasoning that comes after narration or an answer', () => {
    expect(workingSteps([
      ['thinking', 'One.\n\n'], ['thinking', 'Two.\n\n'], ['text', 'Three.'], ['text', 'Four.'],
      ['thinking', 'Five.\n\n'], ['result', 'Six.'], ['thinking', 'Seven.\n\n'],
    ])).toMatchObject([
      { key: 'msg:msg_step_0', thinking: 'One.\n\nTwo.', narration: 'Three.\n\nFour.', prose: '' },
      { key: 'msg:msg_step_4', thinking: 'Five.', narration: '', prose: 'Six.' },
      { key: 'msg:msg_step_6', thinking: 'Seven.', narration: '', prose: '' },
    ])
  })
})

it('counts the items since the last answer, and always the newest', () => {
  const step = (key: string) => assistant(key, '')
  const [before, answer, first, second, newestAnswer] = [step('before'), assistant('answer'), step('first'), step('second'), assistant('newest')]
  expect([...itemsSinceLastAnswer([before, answer, first, file('shared', true), second])]).toEqual([second, first])
  expect([...itemsSinceLastAnswer([before, answer, first, newestAnswer])]).toEqual([newestAnswer, first])
  expect([...itemsSinceLastAnswer([])]).toEqual([])
})

it('joins adjacent steps across turns until a notification, marker or reasoning appears', () => {
  const step = (key: string) => ({ ...assistant(key, ''), narration: key })
  const ts = '2026-01-01T10:00:05Z'
  const last = step('last')
  const groups = adjacentNarrationGroups([
    { turnId: 'one', ts, notification: null, items: [step('first')] },
    { turnId: 'two', ts, notification: null, items: [last] },
    { turnId: 'three', ts, notification: 'done', items: [
      step('third'), { kind: 'marker', key: 'mark', ts }, step('fourth'),
      { ...step('fifth'), thinking: 'Checked.' },
    ] },
  ])
  expect([...groups.values()].map(group => group.text)).toEqual(['first\n\nlast', 'third', 'fourth', 'fifth'])
  expect([...groups.values()][0]?.last).toBe(last)
})

describe('user attachments', () => {
  function upload(key: string, name: string) {
    const item = file(key, false) as Extract<RenderItem, { kind: 'file' }>
    return { ...item, file: { ...item.file, filename: name, path: `/uploads/br_1/${item.file.file_id}/${name}` } }
  }
  const first = upload('001', 'two words.png')
  const second = upload('002', 'two words.png')
  const prompt = (text: string): RenderItem => ({ ...user('question'), text } as RenderItem)

  it('moves uploads from a previous turn into one prompt in the order sent, preserving the raw text', () => {
    const text = messageWithAttachedFiles('**literal**', [second.file, first.file, second.file])
    const original = transcriptRows([
      { turnId: 'a', items: [assistant('reply'), first, second] },
      { turnId: 'b', items: [prompt(text)] },
    ], false)
    const { rows } = placeUserAttachments(original, 'br_1')
    expect(keysOf(rows)).toEqual(['span:a', 'question'])
    expect(rows[1]).toMatchObject({ item: { text: '**literal**', attachments: [second.file, first.file] } })
    expect(original[3]).toMatchObject({ item: { text } })
  })

  it('matches a file-only send when the upload is outside the loaded page', () => {
    const text = messageWithAttachedFiles('', [first.file])
    const original = transcriptRows([{ turnId: 'b', items: [prompt(text)] }], false)
    expect(placeUserAttachments(original, 'br_1')).toMatchObject({ needsFiles: true, rows: original })
    expect(placeUserAttachments(original, 'br_1', [first.file])).toMatchObject({
      needsFiles: false, rows: [{ item: { text: '', attachments: [first.file] } }],
    })
  })

  it('does not interpret typed paths, agent files, other sessions or unmatched filenames as uploads', () => {
    const line = messageWithAttachedFiles('', [first.file])
    for (const text of ['Example: ' + line, line + '\nmore', 'Attached file: ' + first.file.filename, first.file.path]) {
      const original = transcriptRows([{ turnId: 'a', items: [first, prompt(text)] }], false)
      expect(placeUserAttachments(original, 'br_1').rows).toEqual(original)
    }
    const original = transcriptRows([{ turnId: 'a', items: [prompt(line)] }], false)
    expect(placeUserAttachments(original, 'br_1', [
      { ...first.file, shared_by: 'agent' }, { ...first.file, session_id: 'br_2' }, second.file,
    ]).rows).toEqual(original)
  })
})

describe('transcriptRows', () => {
  it('draws a turn as the person\'s message and one agent row', () => {
    const rows = transcriptRows([{ turnId: 'turn_1', items: [user('e_1'), assistant('msg:a'), assistant('msg:b')] }], false)
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1'])
    expect(spanItemKeys(rows[1])).toEqual([['msg:a', 'msg:b']])
  })

  // The server restores a conversation as the harness starts for the person's message,
  // so the notice lands between that message and the reply, inside the agent's row.
  it('keeps a restored-conversation notice in the agent\'s row, before the reply', () => {
    const rows = transcriptRows(
      [{ turnId: 'turn_1', items: [user('e_1'), conversationRestored('e_2'), assistant('msg:a')] }],
      false,
    )
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1'])
    expect(spanItemKeys(rows[1])).toEqual([['e_2', 'msg:a']])
  })

  it('keeps the agent\'s shared file inside its row and gives a person\'s file its own', () => {
    const rows = transcriptRows(
      [{ turnId: 'turn_1', items: [user('e_1'), file('e_2', true), assistant('msg:a'), file('e_3', false)] }],
      false,
    )
    expect(rows.map((row) => row.kind)).toEqual(['user', 'span', 'file'])
    expect(spanItemKeys(rows[1])).toEqual([['e_2', 'msg:a']])
  })

  // The fault this module exists to prevent. A file a person shares carries no turn
  // id, so it joins the turn that is running; what the agent writes after it in that
  // turn is a second agent row begun in the same turn. Both rows were keyed
  // `span:<turn id>`, and React keeps the first of two same-keyed rows in the page
  // when the list's rows are next replaced: it stayed, at its old offset, over the
  // next session opened.
  it('gives each agent row its own key when a person\'s file lands in the middle of a turn', () => {
    const rows = transcriptRows(
      [{ turnId: 'turn_1', items: [user('e_1'), assistant('msg:a'), file('e_2', false), assistant('msg:b')] }],
      false,
    )
    expect(rows.map((row) => row.kind)).toEqual(['user', 'span', 'file', 'span'])
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1', 'e_2', 'span:turn_1:2'])
    expect(new Set(keysOf(rows)).size).toBe(rows.length)
  })

  it('gives each agent row its own key when a person\'s message lands in the middle of a turn', () => {
    const rows = transcriptRows(
      [
        {
          turnId: 'turn_1',
          items: [user('e_1'), assistant('msg:a'), user('e_2'), assistant('msg:b'), user('e_3'), assistant('msg:c')],
        },
      ],
      false,
    )
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1', 'e_2', 'span:turn_1:2', 'e_3', 'span:turn_1:3'])
  })

  it('gives two rows of one entry two keys', () => {
    const rows = transcriptRows(
      [
        { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] },
        { turnId: 'turn_2', items: [user('e_1'), file('e_2', false), file('e_2', false)] },
      ],
      false,
    )
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1', 'e_1:2', 'e_2', 'e_2:2'])
  })

  it('keeps the first agent row\'s key while the turn grows past a file', () => {
    const before = transcriptRows([{ turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] }], true)
    const after = transcriptRows(
      [{ turnId: 'turn_1', items: [user('e_1'), assistant('msg:a'), file('e_2', false), assistant('msg:b')] }],
      true,
    )
    expect(before[1]?.key).toBe('span:turn_1')
    expect(after[1]?.key).toBe('span:turn_1')
  })

  it('continues one agent row through a turn a notification opened', () => {
    const rows = transcriptRows(
      [
        { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] },
        { turnId: 'turn_2', items: [notification('e_2'), assistant('msg:b')] },
        { turnId: 'turn_3', items: [user('e_3'), assistant('msg:c')] },
      ],
      false,
    )
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1', 'e_3', 'span:turn_3'])
    expect(spanItemKeys(rows[1])).toEqual([['msg:a'], ['msg:b']])
    const continued = rows[1]
    expect(continued?.kind === 'span' && continued.segments[1]?.notification).toBe('<task-notification>done</task-notification>')
  })

  it('keys a row begun mid-turn apart from the row that turn continued', () => {
    // turn_2 continues turn_1's row, then a file ends it and the agent writes on.
    const rows = transcriptRows(
      [
        { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] },
        { turnId: 'turn_2', items: [notification('e_2'), assistant('msg:b'), file('e_3', false), assistant('msg:c')] },
      ],
      false,
    )
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1', 'e_3', 'span:turn_2'])
    expect(new Set(keysOf(rows)).size).toBe(rows.length)
  })

  it('marks only the row holding the last turn\'s last answer as streaming', () => {
    const turns = [
      { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] },
      { turnId: 'turn_2', items: [user('e_2'), assistant('msg:b'), file('e_3', false), assistant('msg:c')] },
    ]
    const streaming = (rows: TranscriptRow[]) => rows.map((row) => (row.kind === 'span' ? row.streaming : null))
    expect(streaming(transcriptRows(turns, true))).toEqual([null, false, null, false, null, true])
    expect(streaming(transcriptRows(turns, false))).toEqual([null, false, null, false, null, false])
  })
})

describe('a change of what the session runs on', () => {
  it('is an item of its own, with the change the entry carries', () => {
    const change = { from: { harness: 'codex' }, to: { harness: 'claude_code' } }
    const entry: Entry = {
      id: 'e_1', eventId: 1, turnId: 'turn_1', ts: '2026-12-26T10:00:00Z', kind: 'system', role: 'system', source: 'harness',
      subtype: 'session_handed_off', runChange: change, text: 'Handed off.', primary: true, duplicate: false,
    }
    expect(buildTurnItems({ e_1: entry }, ['e_1'])).toEqual([
      { kind: 'runChange', key: 'e_1', ts: entry.ts, subtype: 'session_handed_off', change, text: 'Handed off.' },
    ])
  })

  const runsOn = (harness: string) => ({ harness, instance_id: `inst_${harness}` })
  const runChange = (key: string, subtype: string, from = 'codex', to = 'claude_code'): RenderItem => ({
    kind: 'runChange', key, ts: '2026-12-26T10:00:00Z', subtype, text: '', change: { from: runsOn(from), to: runsOn(to) },
  })

  it('stands between the reply before it and the reply after it', () => {
    const rows = transcriptRows(
      [
        { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a'), runChange('e_9', 'session_handed_off')] },
        { turnId: 'turn_2', items: [notification('e_10'), assistant('msg:b')] },
      ],
      false,
    )
    expect(rows.map(row => row.kind)).toEqual(['user', 'span', 'runChange', 'span'])
    expect(new Set(rows.map(row => row.key)).size).toBe(rows.length)
  })

  it('stays inside the reply when the agent writes on after it', () => {
    const rows = transcriptRows([{ turnId: 'turn_1', items: [user('e_1'), assistant('msg:a'), runChange('e_5', 'session_model_changed'), assistant('msg:b')] }], false)
    expect(rows.map(row => row.kind)).toEqual(['user', 'span'])
    const afterwards = transcriptRows([{ turnId: 'turn_1', items: [user('e_1'), assistant('msg:a'), runChange('e_5', 'session_forked')] }], false)
    expect(afterwards.map(row => row.kind)).toEqual(['user', 'span', 'runChange'])
  })

  it('leaves each reply under the harness that wrote it', () => {
    const rows = transcriptRows(
      [
        { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a'), runChange('e_9', 'session_handed_off', 'codex', 'claude_code')] },
        { turnId: 'turn_2', items: [user('e_10'), assistant('msg:b'), runChange('e_19', 'session_handed_off', 'claude_code', 'devin')] },
        { turnId: 'turn_3', items: [user('e_20'), assistant('msg:c')] },
      ],
      false,
    )
    expect([...harnessOfSpans(rows).values()]).toEqual(['codex', 'claude_code', 'devin'])
    expect(harnessOfSpans(transcriptRows([{ turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] }], false)).size).toBe(0)
  })
})
