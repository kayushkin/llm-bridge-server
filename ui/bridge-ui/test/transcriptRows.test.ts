import { describe, expect, it } from 'vitest'
import type { Entry } from '@kayushkin/chat-core'
import { buildTurnItems } from '../src/components/chat/TurnList'
import { harnessOfSpans, placeUserAttachments, replyBlocks, transcriptRows, type RenderItem, type SpanSegment, type TranscriptRow, type WorkStep } from '../src/transcriptRows'
import type { SessionNotice } from '../src/sessionNotices'
import { messageWithAttachedFiles } from '../src/sessionFileAttachments'

const narration = (text: string): WorkStep => ({ kind: 'narration', text })
const reasoning = (text: string): WorkStep => ({ kind: 'reasoning', text })
const user = (key: string): RenderItem => ({
  kind: 'user', key, ts: '2026-01-01T10:00:00Z', text: 'a question', entryIds: [key], actor: 'Priya Raman',
})
const assistant = (key: string, prose = 'an answer', steps: WorkStep[] = []): RenderItem => ({
  kind: 'assistant', key, ts: '2026-01-01T10:00:05Z', steps, prose, errors: [], entryIds: [key],
})
const taskDone: SessionNotice = { title: 'Run the tests', outcome: 'succeeded', ending: null, fromChat: null, parts: [] }
const notice = (key: string): RenderItem => ({ kind: 'notice', key, ts: '2026-01-01T10:05:00Z', notice: taskDone })
/** Each block of a reply in short: the lines of a box, or what stands alone. */
const drawn = (segments: SpanSegment[], foldsIntoWork = (_item: unknown, _last: boolean) => false) =>
  replyBlocks(segments, foldsIntoWork).map((block) =>
    block.kind === 'work' ? block.lines.map((line) => ('text' in line ? line.text : line.kind))
      : block.kind === 'answer' ? block.item.prose || 'errors'
        : block.kind === 'item' ? block.item.key : `${block.files.length} images`)
const segment = (turnId: string, items: RenderItem[], opener: SessionNotice | null = null): SpanSegment => ({
  turnId, ts: '2026-01-01T10:00:05Z', notice: opener, items,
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
      { steps: [narration('Checking.'), narration('Testing.')], prose: 'It works.' },
    ])
  })

  it('shows the reported phase while streaming and after a pause', () => {
    const a = streamedText('a', 'Checking.', 'commentary')
    const b = streamedText('b', 'Answer.', 'final_answer')
    for (const live of [true, false]) {
      expect(buildTurnItems({ a }, ['a'], live)).toMatchObject([{ steps: [narration('Checking.')], prose: '' }])
      expect(buildTurnItems({ a, b }, ['a', 'b'], live)).toMatchObject([{ steps: [narration('Checking.')], prose: b.text }])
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
      expect(drawn([segment('one', items)])).toEqual([['First'], kind === 'error' ? 'errors' : 'Message', ['Second']])
    }
  })

  it('still promotes a message without a phase or result after streaming stops', () => {
    const a = streamedText('a', 'Answer.')
    expect(buildTurnItems({ a }, ['a'], true)).toMatchObject([{ steps: [narration('Answer.')], prose: '' }])
    expect(buildTurnItems({ a }, ['a'])).toMatchObject([{ steps: [], prose: a.text }])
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
      { steps: [reasoning('Check the output.\nNext line.'), reasoning('Done.')], prose: '' },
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

  it('drops the blank lines around a step, and a step that is nothing else', () => {
    expect(workingSteps([['thinking', 'Read the log.\n\n'], ['thinking', '\n\n'], ['text', 'Testing.\n']])).toMatchObject([
      { steps: [reasoning('Read the log.'), narration('Testing.')], prose: '' },
    ])
    expect(workingSteps([['thinking', '\n\n']])).toEqual([])
  })

  it('keeps reasoning and narration in the order they came, and starts a new block after an answer', () => {
    expect(workingSteps([
      ['thinking', 'One.\n\n'], ['text', 'Two.'], ['thinking', 'Three.\n\n'], ['result', 'Four.'], ['thinking', 'Five.\n\n'],
    ])).toMatchObject([
      { key: 'msg:msg_step_0', steps: [reasoning('One.'), narration('Two.'), reasoning('Three.')], prose: 'Four.' },
      { key: 'msg:msg_step_4', steps: [reasoning('Five.')], prose: '' },
    ])
  })
})

describe('replyBlocks', () => {
  const step = (key: string) => assistant(key, '', [narration(key)])
  const marker = (key: string): RenderItem => ({ kind: 'marker', key, ts: '2026-01-01T10:00:05Z' })

  it('keeps the work between two answers in one box, notices and compactions included', () => {
    expect(drawn([
      segment('one', [step('first')]),
      segment('two', [assistant('second', '', [reasoning('second')]), marker('mark'), step('third')]),
      segment('three', [step('fourth'), marker('mark'), assistant('fifth', 'Answered.', [reasoning('fifth')]), step('sixth')], taskDone),
      segment('four', [], taskDone),
    ])).toEqual([
      ['first', 'second', 'compaction', 'third', 'notice', 'fourth', 'compaction', 'fifth'], 'Answered.', ['sixth', 'notice'],
    ])
  })

  it('breaks the work at whatever stands alone', () => {
    expect(drawn([segment('one', [step('a'), file('picture', true), step('b'), conversationRestored('restored'), step('c')])]))
      .toEqual([['a'], 'picture', ['b'], 'restored', ['c']])
  })

  it('takes a status line into the work around it, but never one with an error', () => {
    const failed: RenderItem = { ...assistant('e', 'Waiting.'), errors: [{ id: 'x' } as Entry] } as RenderItem
    const segments = [segment('one', [step('a'), assistant('b', ' Waiting on the tests. ')]), segment('two', [failed], taskDone), segment('three', [assistant('c', 'Done.')])]
    expect(drawn(segments, (_item, last) => !last)).toEqual([['a', 'Waiting on the tests.', 'notice'], 'Waiting.', 'Done.'])
  })

  it('says who wrote the newest step, which is the box still being written', () => {
    const last = assistant('b', '', [narration('two')])
    expect(replyBlocks([segment('one', [step('a'), last])], () => false)).toMatchObject([{ kind: 'work', lastWriter: last }])
    expect(replyBlocks([segment('one', [marker('m')], taskDone)], () => false)).toMatchObject([{ kind: 'work', lastWriter: null }])
  })

  it('draws images shared back to back as one grid, within one turn', () => {
    expect(drawn([segment('one', [file('a', true), file('b', true), file('c', true), step('d'), file('e', true)]), segment('two', [file('f', true)])]))
      .toEqual(['3 images', ['d'], 'e', 'f'])
  })

  it('keeps an answer’s key while the work around it is regrouped, and no two blocks share one', () => {
    const segments = [segment('one', [step('a'), assistant('b', 'Waiting.')]), segment('two', [assistant('b', 'Again.', [narration('x')])], taskDone)]
    const answers = (fold: boolean) => replyBlocks(segments, (_item, last) => fold && !last).filter((block) => block.kind === 'answer').map((block) => block.key)
    expect(answers(false)).toEqual(['one:0:b', 'two:1:b'])
    expect(answers(true)).toEqual(['two:1:b'])
    const lineKeys = replyBlocks(segments, () => true).flatMap((block) => (block.kind === 'work' ? block.lines.map((line) => line.key) : [block.key]))
    expect(new Set(lineKeys).size).toBe(lineKeys.length)
  })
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

  it('continues one agent row through a turn a notice opened', () => {
    const rows = transcriptRows(
      [
        { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] },
        { turnId: 'turn_2', items: [notice('e_2'), assistant('msg:b')] },
        { turnId: 'turn_3', items: [user('e_3'), assistant('msg:c')] },
      ],
      false,
    )
    expect(keysOf(rows)).toEqual(['e_1', 'span:turn_1', 'e_3', 'span:turn_3'])
    expect(spanItemKeys(rows[1])).toEqual([['msg:a'], ['msg:b']])
    const continued = rows[1]
    expect(continued?.kind === 'span' && continued.segments[1]?.notice).toBe(taskDone)
  })

  it('keys a row begun mid-turn apart from the row that turn continued', () => {
    // turn_2 continues turn_1's row, then a file ends it and the agent writes on.
    const rows = transcriptRows(
      [
        { turnId: 'turn_1', items: [user('e_1'), assistant('msg:a')] },
        { turnId: 'turn_2', items: [notice('e_2'), assistant('msg:b'), file('e_3', false), assistant('msg:c')] },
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
        { turnId: 'turn_2', items: [notice('e_10'), assistant('msg:b')] },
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

describe('what the person did not write', () => {
  const entry = (id: string, fields: Partial<Entry>): Entry => ({
    id, eventId: 1, turnId: 'turn_1', messageId: `msg_${id}`, ts: '2027-01-01T10:00:05Z',
    kind: 'text', role: 'assistant', source: 'harness', ...fields,
  } as Entry)
  const itemsOf = (entries: Entry[], subagentOf?: string) =>
    buildTurnItems(Object.fromEntries(entries.map((e) => [e.id, e])), entries.map((e) => e.id), false, subagentOf)

  it('draws a subagent\'s words as its own steps, never as this chat\'s answer', () => {
    const items = itemsOf([
      entry('a', { text: 'Starting the two of them.' }),
      entry('b', { kind: 'thinking', text: 'The sleeve is too long.', workOfSessionId: 'br_tailor', messageId: 'theirs' }),
      entry('c', { text: 'The sleeve is done.', workOfSessionId: 'br_tailor', messageId: 'theirs' }),
      entry('d', { kind: 'error', text: 'The scissors broke.', workOfSessionId: 'br_cutter' }),
    ])
    expect(items).toMatchObject([
      { kind: 'assistant', prose: 'Starting the two of them.', steps: [] },
      { kind: 'assistant', prose: '', errors: [], steps: [
        { kind: 'reasoning', text: 'The sleeve is too long.', writtenBySessionId: 'br_tailor' },
        { kind: 'narration', text: 'The sleeve is done.', writtenBySessionId: 'br_tailor' },
        { kind: 'narration', text: 'The scissors broke.', writtenBySessionId: 'br_cutter' },
      ] },
    ])
  })

  it('draws what the harness wrote, and what was for a subagent, as notices', () => {
    const size = '[Image: original 2880x1800, displayed at 2000x1250. Multiply coordinates by 1.44 to map to the original image.]'
    const items = itemsOf([
      entry('a', { role: 'user', text: size, writtenByHarness: true }),
      entry('b', { role: 'user', text: size, writtenByHarness: true, workOfSessionId: 'br_tailor' }),
      entry('c', { role: 'user', text: 'Shorten the sleeve.', workOfSessionId: 'br_tailor' }),
      entry('d', { role: 'user', text: 'Hello.' }),
    ])
    expect(items).toMatchObject([
      { kind: 'notice', notice: { title: 'Harness note: [Image: original 2880x1800, displayed at 2000x1250. Multiply coordinates by 1.44 to map…', parts: [{ kind: 'text', text: size }] } },
      { kind: 'notice', notice: { session: { id: 'br_tailor', leadIn: 'Harness note to' } } },
      { kind: 'notice', notice: { session: { id: 'br_tailor', leadIn: 'Message to' }, parts: [{ kind: 'text', text: 'Shorten the sleeve.' }] } },
      { kind: 'user', actor: 'User' },
    ])
    expect(items[0]).not.toHaveProperty('notice.session')
  })

  it('names the chat that wrote a message, in a notice and in a subagent\'s own chat', () => {
    const passedOn = '<cross-session-message from="uds:/tmp/4242.sock" from-name="Spring fair">\nThe tables are booked.\n</cross-session-message>'
    expect(itemsOf([entry('a', { role: 'user', text: passedOn, senderSessionId: 'br_fair' })])).toMatchObject([
      { kind: 'notice', notice: { title: 'Message from Spring fair', session: { id: 'br_fair', leadIn: 'Message from' } } },
    ])
    expect(itemsOf([
      entry('a', { role: 'user', text: 'Shorten the sleeve.' }),
      entry('b', { role: 'user', text: 'And the hem.', senderSessionId: 'br_other' }),
    ], 'br_lead')).toMatchObject([
      { kind: 'user', writtenBySessionId: 'br_lead' },
      { kind: 'user', writtenBySessionId: 'br_other' },
    ])
  })
})
