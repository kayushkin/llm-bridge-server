import { describe, expect, it } from 'vitest'
import {
  backgroundTaskCountText,
  backgroundTaskKind,
  backgroundTaskKindText,
  backgroundTaskName,
  elapsedInMinutes,
  newestBackgroundTasksFirst,
  stillRunningText,
  type BackgroundTask,
} from '../src/components/chat/backgroundTaskWords'
import { backgroundTaskActivityText, statusActivityText } from '../src/components/chat/sessionStatusWords'

const build: BackgroundTask = {
  task_id: 'b1',
  task_type: 'local_bash',
  description: 'Wait for the test build to end',
  started_at: '2026-12-27T12:00:00Z',
}
const review: BackgroundTask = {
  task_id: 'a1',
  task_type: 'local_agent',
  subagent_type: 'Explore',
  description: 'Find every reader of the list',
  last_tool_name: 'Read',
  started_at: '2026-12-27T12:05:00Z',
  session_id: 'br_child',
}

describe('what a background task is called', () => {
  it('calls a backgrounded shell a command, never an agent', () => {
    expect(backgroundTaskKind(build)).toBe('command')
    expect(backgroundTaskCountText([build])).toBe('1 command')
  })

  it('names an agent by its role', () => {
    expect(backgroundTaskKindText(review)).toBe('Explore agent')
    expect(backgroundTaskKindText({ ...review, subagent_type: undefined })).toBe('agent')
  })

  it('takes a role or a session of its own as an agent when the harness sends no type', () => {
    expect(backgroundTaskKind({ ...build, task_type: undefined, subagent_type: 'worker' })).toBe('agent')
    expect(backgroundTaskKind({ ...build, task_type: undefined, session_id: 'br_x' })).toBe('agent')
  })

  it('does not guess at a kind it does not know', () => {
    expect(backgroundTaskKind({ ...build, task_type: 'remote_watch' })).toBe('task')
    expect(backgroundTaskCountText([{ ...build, task_type: 'remote_watch' }])).toBe('1 task')
  })

  it('counts each kind, agents first', () => {
    expect(backgroundTaskCountText([build, review, { ...build, task_id: 'b2' }])).toBe('1 agent · 2 commands')
    expect(backgroundTaskCountText([])).toBe('')
  })

  it('puts a command sent as its own description on one line', () => {
    expect(backgroundTaskName({ ...build, description: 'until done; do\n  sleep 5\ndone\n' })).toBe('until done; do sleep 5 done')
  })

  it('names a task with no description by its kind', () => {
    expect(backgroundTaskName({ ...build, description: undefined })).toBe('unnamed command')
    expect(backgroundTaskName({ ...review, description: ' ' })).toBe('unnamed Explore agent')
  })
})

describe('how long it has run', () => {
  const at = (timestamp: string) => elapsedInMinutes(build.started_at, Date.parse(timestamp))
  it('counts in minutes, then hours, then days', () => {
    expect(at('2026-12-27T12:00:59Z')).toBe('<1m')
    expect(at('2026-12-27T12:10:30Z')).toBe('10m')
    expect(at('2026-12-27T13:02:00Z')).toBe('1h 02m')
    expect(at('2026-12-29T15:00:00Z')).toBe('2d 3h')
  })

  it('reads a browser clock behind the server as just started, and a bad timestamp as nothing', () => {
    expect(at('2026-12-27T11:59:00Z')).toBe('<1m')
    expect(elapsedInMinutes('', 0)).toBe('')
  })
})

describe('the words for what still runs', () => {
  it('names the newest first and leaves the list it was given alone', () => {
    const tasks = [build, review]
    expect(newestBackgroundTasksFirst(tasks).map((task) => task.task_id)).toEqual(['a1', 'b1'])
    expect(tasks.map((task) => task.task_id)).toEqual(['b1', 'a1'])
    expect(stillRunningText(tasks)).toBe('still running: Find every reader of the list · Wait for the test build to end')
  })

  it('counts what it does not name, and cuts a name as long as a script', () => {
    const many = [1, 2, 3, 4, 5].map((n) => ({ ...build, task_id: `b${n}`, description: `build ${n}` }))
    expect(stillRunningText(many)).toBe('still running: build 1 · build 2 · build 3 · 2 more')
    expect(stillRunningText([{ ...build, description: 'x'.repeat(400) }])).toBe(`still running: ${'x'.repeat(99)}…`)
  })

  it('says nothing when nothing runs', () => {
    expect(stillRunningText([])).toBe('')
    expect(stillRunningText(undefined)).toBe('')
  })

  it('is what a turn that ended over its tasks says it is doing', () => {
    const status = { state: 'background_tasks_running', as_of: 1, subagents: [build] }
    expect(statusActivityText(status)).toBe('still running: Wait for the test build to end')
    expect(statusActivityText({ state: 'background_tasks_running', as_of: 0 })).toBe('background tasks running')
  })
})

describe('what an agent is doing now', () => {
  it('reads the agent\'s own session, input and all', () => {
    const own = {
      state: 'tool_running',
      as_of: 9,
      tools: [{ tool_id: 't1', name: 'Bash', summary: 'go test ./...', started_at: review.started_at }],
    }
    expect(backgroundTaskActivityText(review, own)).toBe('Bash — go test ./...')
  })

  it('gives the last tool its parent heard of while that session is not loaded', () => {
    expect(backgroundTaskActivityText(review, null)).toBe('Read')
  })

  it('claims nothing about a command, which reports nothing while it runs', () => {
    expect(backgroundTaskActivityText({ ...build, last_tool_name: 'Bash' }, null)).toBe('')
  })
})
