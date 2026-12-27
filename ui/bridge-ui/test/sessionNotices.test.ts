import { describe, expect, it } from 'vitest'
import { parseSessionNotice } from '../src/sessionNotices'

const task = (status: string, summary: string, rest = '') =>
  `<task-notification>\n<task-id>b1</task-id>\n<tool-use-id>toolu_1</tool-use-id>\n<output-file>/tmp/b1.output</output-file>\n<status>${status}</status>\n<summary>${summary}</summary>\n${rest}</task-notification>`
const report = (kind: string, body: string) => `<bridge-report kind="${kind}">\n${body}\n</bridge-report>`
const heading = (text: string) => {
  const notice = parseSessionNotice(text)
  return notice && [notice.title, notice.outcome, notice.ending]
}

describe('a background task that ended', () => {
  it.each([
    ['completed', 'Background command "Run the "slow" tests" completed (exit code 0)', ['Run the "slow" tests', 'succeeded', null]],
    ['failed', 'Background command "Build" failed with exit code 3', ['Build', 'failed', 'failed with exit code 3']],
    ['killed', 'Background command "Watch" was stopped after reaching its background time limit', ['Watch', 'stopped', 'was stopped after reaching its background time limit']],
    ['completed', 'Agent "Read the docs" finished', ['Read the docs', 'succeeded', null]],
    ['stopped', "Background shell command didn't finish before the previous session ended", ["Background shell command didn't finish before the previous session ended", 'stopped', null]],
    // Not a status this page knows: it says so by claiming no outcome.
    ['paused', 'Background command "Build" is paused', ['Build', null, 'is paused']],
    // A success that is not a plain one keeps its words.
    ['completed', 'Background command "Search" completed (exit code 1)', ['Search', 'succeeded', 'completed (exit code 1)']],
  ])('%s: %s', (status, summary, expected) => {
    expect(heading(task(status, summary))).toEqual(expected)
  })

  it('keeps an agent’s answer whole, then the note, then every other tag as a fact', () => {
    const answer = '## Found it\n\nThe page uses <summary> and </result> in its text.'
    const usage = '<usage><subagent_tokens>45210</subagent_tokens><tool_uses>12</tool_uses><duration_ms>200400</duration_ms></usage>'
    expect(parseSessionNotice(task('completed', 'Agent "Look" finished', `<note>One note.</note>\n<result>${answer}</result>\n${usage}\n`))).toEqual({
      title: 'Look', outcome: 'succeeded', ending: null, fromChat: null,
      parts: [
        { kind: 'markdown', text: answer },
        { kind: 'text', text: 'One note.' },
        { kind: 'fact', label: 'Task id', value: 'b1' },
        { kind: 'fact', label: 'Output file', value: '/tmp/b1.output' },
        { kind: 'fact', label: 'Usage', value: '45,210 subagent tokens · 12 tool uses · 3m20s' },
      ],
    })
  })

  it('falls back to its words when it has no summary', () => {
    expect(heading('<task-notification>all done</task-notification>')).toEqual(['all done', null, null])
  })
})

describe('a report from the server', () => {
  it.each([
    ['deploy', '[deploy-gate] The deploy of site.example that this session started has finished: it succeeded.\n\nThe ledger…', ['Deploy of site.example', 'succeeded', null]],
    ['deploy', '[deploy-gate] The deploy of dash that this session started has finished: it FAILED (exit 1).\n\nThe ledger…', ['Deploy of dash', 'failed', 'failed (exit 1)']],
    ['session-action', '[session action] The person pressed your button session_action_000012, "Run \\"it\\", then stop", and it succeeded. It worked in session br_1.', ['Button "Run "it", then stop"', 'succeeded', null]],
    ['session-action', '[session action] The person pressed your button session_action_000012, "Deploy", and it ended with its outcome unknown.', ['Button "Deploy"', null, 'ended with its outcome unknown']],
    ['subscription', '[llm-bridge] Your subscription session_subscription_000004 matched: session br_2 ("Tests") is idle.\n\nYou subscribed to wait for: the tests to finish\n\nThe…', ['Waited for: the tests to finish', 'succeeded', 'it happened']],
    ['subscription', '[llm-bridge] Your subscription session_subscription_000004 expired, having sent 0 of 1 messages.\n\nYou subscribed to wait for: a reply\n\nIt…', ['Waited for: a reply', 'stopped', 'the wait ran out']],
    ['restart', '[llm-bridge] The harness process was restarted under this session and it has just been resumed. Your…', ['The harness restarted', null, null]],
    ['restart', '[llm-bridge] Your previous turn did not finish: the harness process was restarted under it…', ['The harness restarted', null, null]],
    ['handoff', '# This chat while you were away\n\nThis chat ran on…', ['The handoff passed on what this agent had not seen', null, null]],
    ['something-new', 'The kettle boiled. Tea is next.', ['The kettle boiled.', null, null]],
  ])('%s: %s', (kind, body, expected) => {
    expect(heading(report(kind, body))).toEqual(expected)
  })

  it('reads the untagged form old chats hold, and drops the sender’s tag from the text', () => {
    const text = '[deploy-gate] The deploy of dash that this session started has finished: it succeeded.\n\nMore.'
    expect(parseSessionNotice(text)).toMatchObject({ title: 'Deploy of dash', parts: [{ kind: 'text', text: text.replace('[deploy-gate] ', '') }] })
  })
})

it('sets a report’s fenced log apart from its words', () => {
  const log = 'building…\n```\nerror: port in use'
  expect(parseSessionNotice(report('deploy', `The log:\n\n\`\`\`\`json\n${log}\n\`\`\`\`\n\nThat is all.`))?.parts).toEqual([
    { kind: 'text', text: 'The log:' }, { kind: 'code', text: log }, { kind: 'text', text: 'That is all.' },
  ])
  expect(parseSessionNotice(report('deploy', 'Cut off:\n```\nerror'))?.parts).toEqual([{ kind: 'text', text: 'Cut off:\n```\nerror' }])
})

describe('a message from another chat', () => {
  it('names the chat and keeps its words', () => {
    expect(parseSessionNotice('<cross-session-message from="uds:/tmp/a.sock" from-name="tests-chat" from-mode="bypass">\nThe build is red.\n</cross-session-message>')).toEqual({
      title: 'Message from tests-chat', outcome: null, ending: null, fromChat: 'tests-chat', parts: [{ kind: 'text', text: 'The build is red.' }],
    })
    expect(heading('<cross-session-message from="uds:/tmp/a.sock">Hi</cross-session-message>')?.[0]).toBe('Message from another chat')
  })
})

it('leaves a person’s message alone, even one that quotes a notice', () => {
  expect(parseSessionNotice('Why did this fail?')).toBeNull()
  expect(parseSessionNotice(`What is this? ${task('failed', 'Background command "Build" failed with exit code 3')}`)).toBeNull()
  expect(parseSessionNotice(`${report('deploy', 'x')} What is this?`)).toBeNull()
})
