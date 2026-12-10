import { describe, expect, it } from 'vitest'
import type { TaskView } from '@kayushkin/background-work-types'
import {
  ALWAYS_ON_TEXT, APPLIES_AT_RESTART_TEXT, appliesAtRestartText, backgroundWorkGroupLabel, backgroundWorkHasRunningRun,
  backgroundWorkSections, backgroundWorkSummary, backgroundWorkURL, descriptionLead, fetchBackgroundWork, fetchNewestRun,
  heldUntil, jobEnabledWrite, jobRunNowWrite, jobScheduleWrite, jobWritesUnavailableReason, lastRunText,
  modelRoleSwitchOptions, newestRunURL, refusalText, relativeTimeText, roleSwitchWrite, rowSettingsOf, runOutputText,
  scheduleDraftChanged, schedulerJobURL, sendBackgroundWorkWrite, settingLockedReason, settingWrite, switchWrite,
  taskKindText, taskProblemText, taskSwitchLockedReason, taskSwitchOf,
} from '../src/backgroundWork'
import { DEFAULT_BRIDGE_ROUTES, type BridgeConfig } from '../src/context'
import { BRIDGE_PAGES, groupForPath, navEntriesFor } from '../src/pages'
import {
  COPY_PROMPT_EDITS, DUMP_DATABASE, FILE_SESSIONS, NAME_SESSIONS, NEWEST_RUN_OUTPUT, NEW_GROUP_TASK, RECORD_USAGE,
  REMIND_ABOUT_TODOS, TIDY_SESSIONS, TRIAGE_QUESTIONS, WATCH_CHATS, backgroundWorkFixture, backgroundWorkFixtureFetch,
  backgroundWorkFixtureRoles, fixtureSetting, type RecordedWrite,
} from './fixtures/backgroundWorkFixture'

const paths = { basePath: '/api/bridge', schedulerBasePath: '/api/bridge/scheduler', modelsBasePath: '/api/bridge/models' }
const NOW = Date.parse('2026-12-10T12:00:00Z')

describe('where the page reads and writes', () => {
  it('reads the bridge on basePath and the scheduler on its own base path', () => {
    expect(backgroundWorkURL('/api/bridge')).toBe('/api/bridge/background-work')
    expect(backgroundWorkURL('')).toBe('/background-work')
    expect(schedulerJobURL('/scheduler', 42)).toBe('/scheduler/api/jobs/42')
    expect(newestRunURL('/api/bridge/scheduler', 42)).toBe('/api/bridge/scheduler/api/jobs/42/runs?limit=1')
  })

  it('says why jobs cannot be changed on a host that does not reach the scheduler, rather than guessing its address', () => {
    expect(jobWritesUnavailableReason('/scheduler')).toBeNull()
    expect(jobWritesUnavailableReason('')).toMatch(/schedulerBasePath is empty/)
  })
})

describe('sections', () => {
  it('groups tasks where each group first appears, keeping the server order inside each', () => {
    const sections = backgroundWorkSections(backgroundWorkFixture)
    expect(sections.map(s => s.group)).toEqual(['sessions', 'models', 'projects_and_work', 'upkeep', 'records', 'widgets'])
    expect(sections.find(s => s.group === 'upkeep')!.tasks.map(t => t.key)).toEqual(['tidy_old_sessions', 'copy_prompt_edits', 'dump_database'])
  })

  it('names each group of the contract in plain English, and none it does not know', () => {
    expect(backgroundWorkGroupLabel('sessions')).toBe('Sessions')
    expect(backgroundWorkGroupLabel('models')).toBe('Models')
    expect(backgroundWorkGroupLabel('projects_and_work')).toBe('Projects and work')
    expect(backgroundWorkGroupLabel('upkeep')).toBe('Upkeep')
    expect(backgroundWorkGroupLabel('records')).toBe('Records')
    expect(backgroundWorkGroupLabel(NEW_GROUP_TASK.group)).toBeNull()
    expect(backgroundWorkGroupLabel('toString')).toBeNull()
  })

  it('counts the tasks, those on, and those with a problem', () => {
    expect(backgroundWorkSummary(backgroundWorkFixture)).toBe('10 tasks · 6 on · 1 with a problem')
    expect(backgroundWorkSummary({ tasks: [RECORD_USAGE] })).toBe('1 task · 1 on')
  })

  it('reads again soon only while a newest run has not finished', () => {
    expect(backgroundWorkHasRunningRun(backgroundWorkFixture)).toBe(true)
    expect(backgroundWorkHasRunningRun({ tasks: [TIDY_SESSIONS, REMIND_ABOUT_TODOS, RECORD_USAGE] })).toBe(false)
  })
})

describe('which control a row shows', () => {
  it('a scheduled task with a job: an on/off switch on the job', () => {
    expect(taskSwitchOf(TIDY_SESSIONS)).toEqual({ control: 'job', jobId: 900001, on: true })
    expect(taskSwitchOf(REMIND_ABOUT_TODOS)).toEqual({ control: 'job', jobId: 900002, on: false })
  })

  it('a scheduled task with no job: no switch, and why', () => {
    const taskSwitch = taskSwitchOf(DUMP_DATABASE)
    expect(taskSwitch.control).toBe('none')
    expect(taskSwitch.control === 'none' && taskSwitch.reason).toMatch(/no job/)
  })

  it('switched by a setting: an on/off switch on that boolean setting, whatever the setting holds', () => {
    const taskSwitch = taskSwitchOf(FILE_SESSIONS)
    expect(taskSwitch.control).toBe('setting')
    expect(taskSwitch.control === 'setting' && taskSwitch.setting.key).toBe('filer.enabled')
    // `on` is the server's `enabled`, never read from the value here.
    expect(taskSwitchOf({ ...FILE_SESSIONS, enabled: false })).toMatchObject({ control: 'setting', on: false })
  })

  it('switched by a model role: the role picker is the switch', () => {
    expect(taskSwitchOf(NAME_SESSIONS)).toMatchObject({ control: 'model_role', on: true, setting: { key: 'renamer.model_role' } })
    expect(taskSwitchOf(TRIAGE_QUESTIONS)).toMatchObject({ control: 'model_role', on: false })
  })

  it('always: no switch, and a note that it cannot be switched off here', () => {
    expect(taskSwitchOf(RECORD_USAGE)).toEqual({ control: 'always' })
    expect(ALWAYS_ON_TEXT).toBe('Always on: this cannot be switched off here.')
  })

  it('refuses to draw a switch the server described wrongly, and says what is wrong', () => {
    const reasonOf = (task: TaskView) => {
      const taskSwitch = taskSwitchOf(task)
      return taskSwitch.control === 'none' ? taskSwitch.reason : null
    }
    expect(reasonOf({ ...FILE_SESSIONS, enabled_setting_key: undefined })).toMatch(/names none/)
    expect(reasonOf({ ...FILE_SESSIONS, settings: [] })).toMatch(/filer.enabled .*did not describe/)
    expect(reasonOf({ ...NAME_SESSIONS, settings: [fixtureSetting({ key: 'renamer.model_role', value_type: 'string' })] }))
      .toMatch(/holds a string, not a model_role/)
    expect(reasonOf({ ...FILE_SESSIONS, settings: [fixtureSetting({ key: 'filer.enabled', value_type: 'duration' })] }))
      .toMatch(/holds a duration, not a boolean/)
    expect(reasonOf({ ...RECORD_USAGE, switched_by: 'a_new_way' })).toMatch(/"a_new_way".*does not know/)
  })

  it('locks a switch read from the environment, and a job on a host without the scheduler', () => {
    expect(taskSwitchLockedReason(taskSwitchOf(WATCH_CHATS), '/scheduler')).toMatch(/read from EXAMPLE_CHATS_ENABLED where the server is started/)
    expect(taskSwitchLockedReason(taskSwitchOf(FILE_SESSIONS), '')).toBeNull()
    expect(taskSwitchLockedReason(taskSwitchOf(TIDY_SESSIONS), '/scheduler')).toBeNull()
    expect(taskSwitchLockedReason(taskSwitchOf(TIDY_SESSIONS), '')).toMatch(/schedulerBasePath is empty/)
    expect(taskSwitchLockedReason(taskSwitchOf(RECORD_USAGE), '')).toBeNull()
    expect(settingLockedReason(FILE_SESSIONS.settings[0])).toBeNull()
  })

  it('lists every setting under its task but the one the switch draws', () => {
    expect(rowSettingsOf(FILE_SESSIONS).map(s => s.key)).toEqual(['filer.model_role', 'filer.wait'])
    expect(rowSettingsOf(NAME_SESSIONS)).toEqual([])
    expect(rowSettingsOf(TIDY_SESSIONS).map(s => s.key)).toEqual(['tidy.summary_model_role'])
    // A switch the page cannot draw leaves its setting in the list, to be seen.
    const broken = { ...FILE_SESSIONS, enabled_setting_key: undefined }
    expect(rowSettingsOf(broken).map(s => s.key)).toEqual(['filer.enabled', 'filer.model_role', 'filer.wait'])
  })

  it('offers Off first in a role switch, then model-store roles with their models', () => {
    expect(modelRoleSwitchOptions(backgroundWorkFixtureRoles, 'efficient')).toEqual([
      { role: '', label: 'Off' },
      { role: 'best', label: 'best — model-large' },
      { role: 'balanced', label: 'balanced — model-medium, then model-small' },
      { role: 'efficient', label: 'efficient — model-small, then model-medium' },
    ])
    expect(modelRoleSwitchOptions(backgroundWorkFixtureRoles, 'retired').at(-1)).toEqual({ role: 'retired', label: 'retired — not a model-store role' })
  })

  it('still offers Off, and the role in force, when model-store cannot be read', () => {
    expect(modelRoleSwitchOptions(null, 'efficient')).toEqual([{ role: '', label: 'Off' }, { role: 'efficient', label: 'efficient' }])
    expect(modelRoleSwitchOptions(null, '')).toEqual([{ role: '', label: 'Off' }])
  })
})

describe('what each write sends', () => {
  const pathsOfHost = { basePath: paths.basePath, schedulerBasePath: paths.schedulerBasePath }

  it('a job switch PATCHes only enabled on the job', () => {
    expect(switchWrite(taskSwitchOf(TIDY_SESSIONS), false, pathsOfHost))
      .toEqual({ method: 'PATCH', url: '/api/bridge/scheduler/api/jobs/900001', body: { enabled: false } })
    expect(jobEnabledWrite('/scheduler', 7, true)).toEqual({ method: 'PATCH', url: '/scheduler/api/jobs/7', body: { enabled: true } })
  })

  it('a setting switch PUTs the boolean as true or false on the bridge', () => {
    expect(switchWrite(taskSwitchOf(FILE_SESSIONS), false, pathsOfHost))
      .toEqual({ method: 'PUT', url: '/api/bridge/settings/filer.enabled', body: { value: 'false' } })
    expect(switchWrite(taskSwitchOf(FILE_SESSIONS), true, pathsOfHost)).toMatchObject({ body: { value: 'true' } })
  })

  it('a role switch PUTs the role, and Off PUTs an empty role', () => {
    const taskSwitch = taskSwitchOf(NAME_SESSIONS)
    if (taskSwitch.control !== 'model_role') throw new Error('expected a role switch')
    expect(roleSwitchWrite('/api/bridge', taskSwitch.setting, '')).toEqual({ method: 'PUT', url: '/api/bridge/settings/renamer.model_role', body: { value: '' } })
    expect(roleSwitchWrite('/api/bridge', taskSwitch.setting, 'balanced')).toMatchObject({ body: { value: 'balanced' } })
    // The on/off switch has nothing to send for a role switch, nor for a task
    // with no switch.
    expect(switchWrite(taskSwitch, false, pathsOfHost)).toBeNull()
    expect(switchWrite(taskSwitchOf(RECORD_USAGE), false, pathsOfHost)).toBeNull()
    expect(switchWrite(taskSwitchOf(DUMP_DATABASE), true, pathsOfHost)).toBeNull()
  })

  it('a setting key is escaped into the path, as the Service settings page sends it', () => {
    expect(settingWrite('', 'a/b', 'x').url).toBe('/settings/a%2Fb')
  })

  it('a new schedule PATCHes only the trimmed cron line, and only when it changed', () => {
    expect(jobScheduleWrite('/scheduler', 900001, '  0 5 * * *  ')).toEqual({ method: 'PATCH', url: '/scheduler/api/jobs/900001', body: { schedule: '0 5 * * *' } })
    const job = TIDY_SESSIONS.job!
    expect(scheduleDraftChanged(job, '15 4 * * *')).toBe(false)
    expect(scheduleDraftChanged(job, ' 15 4 * * * ')).toBe(false)
    expect(scheduleDraftChanged(job, '   ')).toBe(false)
    expect(scheduleDraftChanged(job, '0 5 * * *')).toBe(true)
  })

  it('Run now POSTs to the job with no body', () => {
    expect(jobRunNowWrite('/scheduler', 900001)).toEqual({ method: 'POST', url: '/scheduler/api/jobs/900001/run', body: null })
  })

  it('sends JSON for a write with a body and none for one without', async () => {
    const writes: RecordedWrite[] = []
    const fetchFn = backgroundWorkFixtureFetch(paths, writes)
    expect(await sendBackgroundWorkWrite(fetchFn, jobEnabledWrite(paths.schedulerBasePath, 900002, true))).toEqual({ ok: true })
    expect(await sendBackgroundWorkWrite(fetchFn, jobRunNowWrite(paths.schedulerBasePath, 900002))).toEqual({ ok: true })
    expect(writes).toEqual([
      { method: 'PATCH', url: '/api/bridge/scheduler/api/jobs/900002', body: { enabled: true } },
      { method: 'POST', url: '/api/bridge/scheduler/api/jobs/900002/run', body: null },
    ])
  })

  it('shows a refusal as the server wrote it, after the method, address and status', async () => {
    const refusal = '{"error":"invalid cron expression","status":400,"details":"expected 5 fields"}'
    const fetchFn = async () => new Response(refusal, { status: 400, headers: { 'Content-Type': 'application/json' } })
    expect(await sendBackgroundWorkWrite(fetchFn, jobScheduleWrite('/scheduler', 9, 'every day')))
      .toEqual({ ok: false, error: `PATCH /scheduler/api/jobs/9 → 400: ${refusal}` })
    expect(refusalText('POST', '/scheduler/api/jobs/9/run', 503, '')).toBe('POST /scheduler/api/jobs/9/run → 503')
    const unreachable = async (): Promise<Response> => { throw new Error('network down') }
    expect(await sendBackgroundWorkWrite(unreachable, jobRunNowWrite('/scheduler', 9))).toEqual({ ok: false, error: 'network down' })
  })
})

describe('reads', () => {
  it('reads the view from the bridge', async () => {
    const answer = await fetchBackgroundWork(backgroundWorkFixtureFetch(paths), paths.basePath)
    expect(answer.phase).toBe('loaded')
    expect(answer.phase === 'loaded' && answer.view.tasks.length).toBe(10)
  })

  it('tells a server built before the route by its plain-text 404, and treats a JSON 404 as an error', async () => {
    const older = await fetchBackgroundWork(backgroundWorkFixtureFetch(paths), '/elsewhere')
    expect(older).toEqual({ phase: 'not_served' })
    const refused = async () => new Response('{"error":{"code":"operator_route","message":"operators only"}}', { status: 404, headers: { 'Content-Type': 'application/json' } })
    const answer = await fetchBackgroundWork(refused, '')
    expect(answer.phase).toBe('failed')
    expect(answer.phase === 'failed' && answer.error).toMatch(/^GET \/background-work → 404: \{"error"/)
  })

  it('refuses an answer that holds no list of tasks', async () => {
    const odd = async () => new Response('{"rows":[]}', { status: 200, headers: { 'Content-Type': 'application/json' } })
    expect((await fetchBackgroundWork(odd, '')).phase).toBe('failed')
  })

  it('reads the newest run with its output from the scheduler', async () => {
    const fetchFn = backgroundWorkFixtureFetch(paths)
    expect(await fetchNewestRun(fetchFn, paths.schedulerBasePath, 900001)).toEqual({ ok: true, run: NEWEST_RUN_OUTPUT })
    expect(await fetchNewestRun(fetchFn, paths.schedulerBasePath, 900002)).toEqual({ ok: true, run: null })
    expect(runOutputText(NEWEST_RUN_OUTPUT)).toBe('archived 12 sessions\nnone failed\n')
    expect(runOutputText({ ...NEWEST_RUN_OUTPUT, output: '' })).toBe('(this run wrote no output)')
  })
})

describe('words', () => {
  it('names a task that applies at restart, and says nothing for one that does not', () => {
    expect(appliesAtRestartText(WATCH_CHATS)).toBe(APPLIES_AT_RESTART_TEXT)
    expect(APPLIES_AT_RESTART_TEXT).toBe('takes effect at the next restart')
    expect(appliesAtRestartText(FILE_SESSIONS)).toBe('')
  })

  it("shows the server's problem as it wrote it, or nothing", () => {
    expect(taskProblemText(DUMP_DATABASE)).toBe(DUMP_DATABASE.problem)
    expect(taskProblemText(TIDY_SESSIONS)).toBe('')
    expect(taskProblemText({ ...TIDY_SESSIONS, problem: '  \n' })).toBe('')
  })

  it('names how a task runs', () => {
    expect(taskKindText(TIDY_SESSIONS)).toBe('scheduled')
    expect(taskKindText(FILE_SESSIONS)).toBe('inside the server')
  })

  it('leads with the first sentence and says when more follows', () => {
    expect(descriptionLead('Moves old sessions. Switching it off leaves them.')).toEqual({ lead: 'Moves old sessions.', more: true })
    expect(descriptionLead('One sentence only.')).toEqual({ lead: 'One sentence only.', more: false })
    expect(descriptionLead('Reads files, e.g. the log. Then stops.')).toEqual({ lead: 'Reads files, e.g. the log.', more: true })
    expect(descriptionLead('First line\nsecond line')).toEqual({ lead: 'First line', more: true })
    expect(descriptionLead('Runs `go test`. `make` follows.')).toEqual({ lead: 'Runs `go test`.', more: true })
  })

  it('shows a hold only while it is in force', () => {
    expect(heldUntil(REMIND_ABOUT_TODOS.job!, NOW)).toBe('2026-12-20T08:00:00Z')
    expect(heldUntil(REMIND_ABOUT_TODOS.job!, Date.parse('2026-12-21T00:00:00Z'))).toBeNull()
    expect(heldUntil(TIDY_SESSIONS.job!, NOW)).toBeNull()
  })

  it('says how far a time is from now, and nothing for one it cannot read', () => {
    expect(relativeTimeText('2026-12-10T12:55:00Z', NOW)).toBe('in 55m')
    expect(relativeTimeText('2026-12-10T09:00:00Z', NOW)).toBe('3h ago')
    expect(relativeTimeText('2026-12-08T12:00:00Z', NOW)).toBe('2d ago')
    expect(relativeTimeText('2026-12-10T12:00:20Z', NOW)).toBe('just now')
    expect(relativeTimeText('not a time', NOW)).toBe('')
  })

  it('names the newest run by how it ended, or that it is still running', () => {
    expect(lastRunText(TIDY_SESSIONS.last_run!, NOW)).toBe('success 1h ago')
    expect(lastRunText(REMIND_ABOUT_TODOS.last_run!, NOW)).toBe('error 16h ago')
    expect(lastRunText(COPY_PROMPT_EDITS.last_run!, Date.parse('2026-12-10T12:02:00Z'))).toBe('running, started 2m ago')
  })
})

describe('the page in the registry', () => {
  const config = (overrides: Partial<BridgeConfig> = {}): BridgeConfig => ({
    fetch: async () => new Response(), basePath: '', modelsBasePath: '', schedulerBasePath: '', routes: DEFAULT_BRIDGE_ROUTES, ...overrides,
  } as BridgeConfig)

  it('is listed in System on every host, since it reads the bridge itself', () => {
    const page = BRIDGE_PAGES.find(p => p.route === 'backgroundWork')
    expect(page).toMatchObject({ label: 'Background work', group: 'system', listed: true })
    expect(page?.available).toBeUndefined()
    const entries = navEntriesFor(config(), { showConformance: false, showServiceInventory: false })
    expect(entries.find(e => e.label === 'Background work')).toMatchObject({ to: '/background-work', group: 'system' })
    expect(groupForPath('/background-work', DEFAULT_BRIDGE_ROUTES)).toBe('system')
  })
})
