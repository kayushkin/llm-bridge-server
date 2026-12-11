// Made-up background work, shaped as GET /background-work answers it, for the
// Background work page's tests and for looking at the page without a server.
// Every key, id, setting and role here is invented. It holds one task of each
// kind the page draws differently:
//   - a scheduled job that is on and last succeeded, with a model role;
//   - a scheduled job that is off, held, whose newest run failed;
//   - a scheduled job still running;
//   - a scheduled task with no job, because adoption found two;
//   - a loop switched by a boolean setting, with a role and a duration;
//   - a turn-end pass switched by its model role, on and off;
//   - a loop that cannot be switched off;
//   - a loop read at start whose switch is set by the environment;
//   - a worker task that acts as a principal, and one whose first run has
//     not made its principal yet;
//   - a task in a group this page has no name for;
//   - a Harnesses group: a watcher for the whole group, then for each of
//     three harnesses a session file switch and an updater, one harness up
//     to date, one behind and one whose program cannot be read.
// `backgroundWorkFixtureFetch` answers the page's reads from it, and records
// every write without changing anything, so a test or a dev server can look
// at what the page would send.

import type { HarnessView, JobView, PrincipalView, RunView, TaskView, View } from '@kayushkin/background-work-types'
import type { ServiceSetting } from '@kayushkin/llm-bridge-types'
import type { Run } from '@kayushkin/scheduler-types'
import type { ModelStoreRoles } from '../../src/types-model-store'

export const backgroundWorkFixtureRoles: ModelStoreRoles = {
  canonical: ['best', 'balanced', 'efficient'],
  roles: { best: 'model-large', balanced: 'model-medium', efficient: 'model-small' },
  models: {
    best: ['model-large'],
    balanced: ['model-medium', 'model-small'],
    efficient: ['model-small', 'model-medium'],
  },
}

export function fixtureSetting(over: Partial<ServiceSetting>): ServiceSetting {
  return {
    key: 'example.setting', environment_variable: 'EXAMPLE_SETTING', kind: 'behavior', value_type: 'string',
    description: 'A made-up setting.', value: '', is_set: false, source: 'default', default_value: '',
    required: false, editable: true, notes: [], ...over,
  }
}

function job(over: Partial<JobView>): JobView {
  return { id: 900001, schedule: '0 3 * * *', enabled: true, timeout_seconds: 300, ...over }
}

function run(over: Partial<RunView>): RunView {
  return { id: 700001, status: 'success', started_at: '2026-12-10T11:00:00Z', finished_at: '2026-12-10T11:00:04Z', ...over }
}

function task(over: Partial<TaskView> & Pick<TaskView, 'key' | 'title' | 'group' | 'kind' | 'switched_by'>): TaskView {
  return {
    description: 'Does a made-up thing. Switching it off stops the made-up thing.',
    enabled: true, settings: [], ...over,
  }
}

export const TIDY_SESSIONS = task({
  key: 'tidy_old_sessions', title: 'Tidy old sessions', group: 'upkeep', kind: 'scheduled', switched_by: 'scheduler_job',
  description: 'Moves sessions nobody has touched in a month to the archive. Switching it off leaves them in the list.',
  job: job({ id: 900001, schedule: '15 4 * * *', next_run_at: '2026-12-11T04:15:00Z' }),
  last_run: run({ id: 700011 }),
  settings: [fixtureSetting({
    key: 'tidy.summary_model_role', environment_variable: 'EXAMPLE_TIDY_SUMMARY_MODEL_ROLE', value_type: 'model_role',
    description: 'The role that writes each archived session a one-line summary.', value: 'efficient', is_set: true, source: 'stored', default_value: 'efficient',
  })],
})

export const WORKER_PRINCIPAL: PrincipalView = { id: 'principal_000901', display_name: 'Background work: Remind about todos' }
export const SPARE_PRINCIPAL: PrincipalView = { id: 'principal_000902', display_name: 'Spare service' }

export const REMIND_ABOUT_TODOS = task({
  key: 'remind_about_todos', title: 'Remind about todos', group: 'records', kind: 'scheduled', switched_by: 'scheduler_job',
  enabled: false, acts_as_principal: true, principal: WORKER_PRINCIPAL,
  job: job({ id: 900002, schedule: '*/10 * * * *', enabled: false, hold_until: '2026-12-20T08:00:00Z' }),
  last_run: run({ id: 700021, status: 'error', started_at: '2026-12-09T20:00:00Z', finished_at: '2026-12-09T20:00:31Z' }),
})

export const COPY_PROMPT_EDITS = task({
  key: 'copy_prompt_edits', title: 'Carry prompt-file edits back', group: 'upkeep', kind: 'scheduled', switched_by: 'scheduler_job',
  job: job({ id: 900003, schedule: '*/15 * * * *', next_run_at: '2026-12-10T12:15:00Z' }),
  last_run: run({ id: 700031, status: 'running', started_at: '2026-12-10T12:00:00Z', finished_at: undefined }),
})

export const DUMP_DATABASE = task({
  key: 'dump_database', title: 'Dump the database', group: 'upkeep', kind: 'scheduled', switched_by: 'scheduler_job',
  enabled: false,
  problem: 'Two shell jobs run this task (900101 and 900102), so neither was adopted. Delete or switch off the extra one.',
})

export const FILE_SESSIONS = task({
  key: 'file_sessions_into_projects', title: 'File sessions into projects', group: 'projects_and_work', kind: 'continuous', switched_by: 'setting',
  enabled_setting_key: 'filer.enabled',
  settings: [
    fixtureSetting({ key: 'filer.enabled', environment_variable: 'EXAMPLE_FILER_ENABLED', value_type: 'boolean', value: 'true', is_set: true, source: 'stored', default_value: 'true' }),
    fixtureSetting({ key: 'filer.model_role', environment_variable: 'EXAMPLE_FILER_MODEL_ROLE', value_type: 'model_role', value: 'balanced', is_set: true, source: 'default', default_value: 'balanced' }),
    fixtureSetting({ key: 'filer.wait', environment_variable: 'EXAMPLE_FILER_WAIT', value_type: 'duration', value: '5m', is_set: true, source: 'default', default_value: '5m' }),
  ],
})

export const NAME_SESSIONS = task({
  key: 'name_sessions', title: 'Name sessions', group: 'sessions', kind: 'continuous', switched_by: 'model_role',
  enabled_setting_key: 'renamer.model_role',
  settings: [fixtureSetting({ key: 'renamer.model_role', environment_variable: 'EXAMPLE_RENAMER_MODEL_ROLE', value_type: 'model_role', value: 'efficient', is_set: true, source: 'stored', default_value: 'efficient' })],
})

export const TRIAGE_QUESTIONS = task({
  key: 'triage_questions', title: 'Triage questions', group: 'sessions', kind: 'continuous', switched_by: 'model_role',
  enabled: false, enabled_setting_key: 'triage.model_role',
  settings: [fixtureSetting({ key: 'triage.model_role', environment_variable: 'EXAMPLE_TRIAGE_MODEL_ROLE', value_type: 'model_role', value: '', is_set: false, source: 'stored', default_value: 'balanced' })],
})

export const RECORD_USAGE = task({
  key: 'record_usage', title: 'Record token usage', group: 'models', kind: 'continuous', switched_by: 'always',
})

export const WATCH_CHATS = task({
  key: 'watch_chats', title: 'Watch chat accounts', group: 'records', kind: 'continuous', switched_by: 'setting',
  enabled: false, enabled_setting_key: 'chats.enabled', applies_at_restart: true,
  settings: [fixtureSetting({
    key: 'chats.enabled', environment_variable: 'EXAMPLE_CHATS_ENABLED', value_type: 'boolean', value: 'false', is_set: true,
    source: 'environment', default_value: 'false', editable: false,
  })],
})

export const REVIEW_TOOLS = task({
  key: 'review_tools', title: 'Review new tools', group: 'models', kind: 'scheduled', switched_by: 'scheduler_job',
  description: 'Keeps one todo listing the tools a person should look at. Switching it off leaves new tools off with nobody told.',
  acts_as_principal: true,
  job: job({ id: 900004, schedule: '30 8 * * *', next_run_at: '2026-12-11T08:30:00Z' }),
})

export const NEW_GROUP_TASK = task({
  key: 'count_widgets', title: 'Count widgets', group: 'widgets', kind: 'continuous', switched_by: 'always',
})

export const WATCH_OUTSIDE_SESSIONS = task({
  key: 'watch_outside_sessions', title: 'Watch for sessions run outside the bridge', group: 'harnesses', kind: 'continuous', switched_by: 'always',
  description: 'Every poll interval, asks the wrapper of each harness below whose session files it may read which of them changed, and brings those conversations into the session list.',
  settings: [fixtureSetting({ key: 'outside.poll_interval', environment_variable: 'EXAMPLE_OUTSIDE_POLL_INTERVAL', value_type: 'duration', value: '10s', is_set: true, source: 'default', default_value: '10s' })],
})

function sessionFileSync(harness: string, label: string, on: boolean, problem?: string): TaskView {
  const key = `outside.${harness}.enabled`
  return task({
    key: `sync_${harness}`, title: `Sync ${label} sessions run outside the bridge`, group: 'harnesses', harness, kind: 'continuous', switched_by: 'setting',
    description: `Lets the watcher read ${label}'s session files. Off, the server reads none of them on its own.`,
    enabled: on, enabled_setting_key: key, problem,
    settings: [fixtureSetting({ key, environment_variable: `EXAMPLE_OUTSIDE_${harness.toUpperCase()}_ENABLED`, value_type: 'boolean', value: on ? 'true' : 'false', is_set: true, source: on ? 'default' : 'stored', default_value: 'true' })],
  })
}

function updater(harness: string, label: string, over: Partial<TaskView>): TaskView {
  return task({
    key: `update_${harness}`, title: `Update ${label}`, group: 'harnesses', harness, kind: 'scheduled', switched_by: 'scheduler_job',
    description: `Installs the newest release of ${label}'s program when the one here is older. A run fails unless the program names the newest release afterwards.`,
    ...over,
  })
}

export const SYNC_CLAUDE_CODE = sessionFileSync('claude_code', 'Claude Code', true)
export const UPDATE_CLAUDE_CODE = updater('claude_code', 'Claude Code', {
  job: job({ id: 900011, schedule: '15 4 * * *', next_run_at: '2026-12-11T04:15:00Z' }),
  last_run: run({ id: 700111, started_at: '2026-12-10T04:15:00Z', finished_at: '2026-12-10T04:15:41Z' }),
})
export const SYNC_CODEX = sessionFileSync('codex', 'Codex', false)
export const UPDATE_CODEX = updater('codex', 'Codex', {
  job: job({ id: 900012, schedule: '20 4 * * *', next_run_at: '2026-12-11T04:20:00Z' }),
  last_run: run({ id: 700112, status: 'error', started_at: '2026-12-10T04:20:00Z', finished_at: '2026-12-10T04:20:09Z' }),
})
export const SYNC_DEVIN = sessionFileSync('devin', 'Devin', true, 'llm-bridge-devin is not installed here, so the watcher skips Devin.')
export const UPDATE_DEVIN = updater('devin', 'Devin', {
  enabled: false, job: job({ id: 900013, schedule: '25 4 * * *', enabled: false }),
})

export const HARNESS_HEADS: HarnessView[] = [
  {
    harness: 'claude_code', label: 'Claude Code', emoji: '💻', tint: '#d97757', program: 'claude',
    installed_version: '2.1.341', installed_version_read_at: '2026-12-10T11:59:30Z',
    newest_version: '2.1.341', newest_version_checked_at: '2026-12-10T04:15:41Z',
  },
  {
    harness: 'codex', label: 'Codex', emoji: '📖', tint: '#10a37f', program: 'codex',
    installed_version: '0.177.1', installed_version_read_at: '2026-12-10T11:59:30Z',
    newest_version: '0.178.0', newest_version_checked_at: '2026-12-10T04:20:09Z',
  },
  {
    harness: 'devin', label: 'Devin', emoji: '🛰️', tint: '#2f6fed', program: 'devin',
    installed_version_error: 'devin --version: exit status 127: bash: devin: command not found', installed_version_read_at: '2026-12-10T11:59:30Z',
  },
]

export const backgroundWorkFixture: View = {
  tasks: [
    NAME_SESSIONS, TRIAGE_QUESTIONS, RECORD_USAGE, REVIEW_TOOLS, FILE_SESSIONS, TIDY_SESSIONS, COPY_PROMPT_EDITS, DUMP_DATABASE,
    REMIND_ABOUT_TODOS, WATCH_CHATS, NEW_GROUP_TASK,
    WATCH_OUTSIDE_SESSIONS, SYNC_CLAUDE_CODE, UPDATE_CLAUDE_CODE, SYNC_CODEX, UPDATE_CODEX, SYNC_DEVIN, UPDATE_DEVIN,
  ],
  harnesses: HARNESS_HEADS,
  principal_choices: [WORKER_PRINCIPAL, SPARE_PRINCIPAL],
}

export const NEWEST_RUN_OUTPUT: Run = {
  id: 700011, job_id: 900001, status: 'success', started_at: '2026-12-10T11:00:00Z', finished_at: '2026-12-10T11:00:04Z',
  output: 'archived 12 sessions\nnone failed\n',
}

/** A write the fixture fetch was asked for. */
export interface RecordedWrite {
  method: string
  url: string
  body: unknown
}

/** Answers the page's reads from the fixture at the given base paths, and
 *  records each write in `writes` and answers it 200 without changing the
 *  fixture. Anything else is a plain-text 404, as a router answers. */
export function backgroundWorkFixtureFetch(paths: { basePath: string; schedulerBasePath: string; modelsBasePath: string }, writes: RecordedWrite[] = []) {
  return async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
    const method = init?.method ?? 'GET'
    const json = (value: unknown) => new Response(JSON.stringify(value), { status: 200, headers: { 'Content-Type': 'application/json' } })
    if (method !== 'GET') {
      writes.push({ method, url, body: typeof init?.body === 'string' ? JSON.parse(init.body) as unknown : null })
      return json({})
    }
    if (url === `${paths.basePath}/background-work`) return json(backgroundWorkFixture)
    if (url === `${paths.modelsBasePath}/api/roles`) return json(backgroundWorkFixtureRoles)
    const runs = /\/api\/jobs\/(\d+)\/runs/.exec(url)
    if (runs && url.startsWith(paths.schedulerBasePath)) return json(Number(runs[1]) === NEWEST_RUN_OUTPUT.job_id ? [NEWEST_RUN_OUTPUT] : [])
    return new Response('404 page not found\n', { status: 404, headers: { 'Content-Type': 'text/plain; charset=utf-8' } })
  }
}
