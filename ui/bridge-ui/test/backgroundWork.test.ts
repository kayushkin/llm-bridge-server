import { describe, expect, it } from 'vitest'
import type { TaskView } from '@kayushkin/background-work-types'
import {
  ALWAYS_ON_TEXT, APPLIES_AT_RESTART_TEXT, appliesAtRestartText, backgroundWorkGroupLabel, backgroundWorkHasRunningRun,
  backgroundWorkSections, backgroundWorkSummary, backgroundWorkURL, compareReleases, deployedRevisionText, matchingRepositoryUpdates, fetchBackgroundWork, fetchNewestRun,
  groupIsPerHarness, harnessSubsectionsOf, harnessVersionState, heldUntil, installedVersionText, jobEnabledWrite, jobRunNowWrite,
  jobScheduleWrite, jobWritesUnavailableReason, lastRunText, modelRoleSwitchOptions, newestRunURL, newestVersionText, noRunText,
  openTaskKeysStillListed, parseOpenTaskKeys, principalLabel, principalOptionsOf, refusalText, relativeTimeText, roleSwitchWrite,
  rowSettingsOf, runOutputText, scheduleDraftChanged, schedulerJobURL, sendBackgroundWorkWrite, settingLockedReason, settingWrite,
  switchWrite, taskAnchorId, taskKeyOfHash, taskKindText, taskPrincipalWrite, taskProblemText, taskSwitchLockedReason, taskSwitchOf,
  tasksSummary, withTaskOpen,
} from '../src/backgroundWork'
import { DEFAULT_BRIDGE_ROUTES, type BridgeConfig } from '../src/context'
import { BRIDGE_PAGES, groupForPath, navEntriesFor } from '../src/pages'
import {
  COPY_PROMPT_EDITS, DUMP_DATABASE, FILE_SESSIONS, HARNESS_HEADS, NAME_SESSIONS, NEWEST_RUN_OUTPUT, NEW_GROUP_TASK, RECORD_USAGE,
  REMIND_ABOUT_TODOS, REVIEW_TOOLS, SPARE_PRINCIPAL, SYNC_CLAUDE_CODE, SYNC_CODEX, SYNC_DEVIN, TIDY_SESSIONS, TRIAGE_QUESTIONS,
  UPDATE_CLAUDE_CODE, UPDATE_CODEX, UPDATE_DEVIN, WATCH_CHATS, WATCH_OUTSIDE_SESSIONS, WORKER_PRINCIPAL, backgroundWorkFixture,
  backgroundWorkFixtureFetch, backgroundWorkFixtureRoles, fixtureSetting, type RecordedWrite,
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
    expect(sections.map(s => s.group)).toEqual(['sessions', 'models', 'projects_and_work', 'upkeep', 'records', 'widgets', 'harnesses'])
    expect(sections.find(s => s.group === 'upkeep')!.tasks.map(t => t.key)).toEqual(['tidy_old_sessions', 'copy_prompt_edits', 'dump_database'])
  })

  it('names each group of the contract in plain English, and none it does not know', () => {
    expect(backgroundWorkGroupLabel('sessions')).toBe('Sessions')
    expect(backgroundWorkGroupLabel('models')).toBe('Models')
    expect(backgroundWorkGroupLabel('projects_and_work')).toBe('Projects and work')
    expect(backgroundWorkGroupLabel('upkeep')).toBe('Upkeep')
    expect(backgroundWorkGroupLabel('records')).toBe('Records')
    expect(backgroundWorkGroupLabel('harnesses')).toBe('Harnesses')
    expect(backgroundWorkGroupLabel('repositories')).toBe('Repository updates')
    expect(backgroundWorkGroupLabel(NEW_GROUP_TASK.group)).toBeNull()
    expect(backgroundWorkGroupLabel('toString')).toBeNull()
  })

  it('filters repository cards by name and distinguishes a missing deploy from a known commit', () => {
    const tasks = [
      { ...UPDATE_CODEX, group: 'repositories', repository_id: 7, title: 'Update server', deployed_commit: 'abcdef123456' },
      { ...UPDATE_CODEX, group: 'repositories', repository_id: 9, title: 'Update client' },
    ]
    expect(matchingRepositoryUpdates(tasks, ' SerVER ')).toEqual([tasks[0]])
    expect(matchingRepositoryUpdates(tasks, 'other')).toEqual([])
    expect(matchingRepositoryUpdates(tasks, '')).toEqual(tasks)
    expect(deployedRevisionText(tasks[0])).toBe('Deployed abcdef123')
    expect(deployedRevisionText(tasks[1])).toBe('No deploy recorded')
  })

  it('counts the tasks, those on, and those with a problem', () => {
    expect(backgroundWorkSummary(backgroundWorkFixture)).toBe('18 tasks · 12 on · 2 with a problem')
    expect(backgroundWorkSummary({ tasks: [RECORD_USAGE], harnesses: [], principal_choices: [] })).toBe('1 task · 1 on')
    expect(tasksSummary([SYNC_CODEX, SYNC_DEVIN])).toBe('2 tasks · 1 on · 1 with a problem')
  })

  it('splits the Harnesses group into its own work and a part per harness, in the order the server describes them', () => {
    const harnesses = backgroundWorkSections(backgroundWorkFixture).find(s => s.group === 'harnesses')!
    const parts = harnessSubsectionsOf(harnesses.tasks, HARNESS_HEADS)
    expect(parts.groupWide.map(t => t.key)).toEqual([WATCH_OUTSIDE_SESSIONS.key])
    expect(parts.harnesses.map(p => [p.harness, p.head?.label, p.tasks.map(t => t.key)])).toEqual([
      ['claude_code', 'Claude Code', [SYNC_CLAUDE_CODE.key, UPDATE_CLAUDE_CODE.key]],
      ['codex', 'Codex', [SYNC_CODEX.key, UPDATE_CODEX.key]],
      ['devin', 'Devin', [SYNC_DEVIN.key, UPDATE_DEVIN.key]],
    ])
    expect(groupIsPerHarness('harnesses')).toBe(true)
    expect(groupIsPerHarness('upkeep')).toBe(false)
  })

  it('keeps a harness a task names but the server did not describe, by its key, after the described ones', () => {
    const parts = harnessSubsectionsOf([UPDATE_CODEX, { ...UPDATE_DEVIN, harness: 'newcomer' }], [HARNESS_HEADS[1]])
    expect(parts.harnesses.map(p => [p.harness, p.head?.harness ?? null])).toEqual([['codex', 'codex'], ['newcomer', null]])
    // A head with no task is not drawn.
    expect(harnessSubsectionsOf([UPDATE_CODEX], HARNESS_HEADS).harnesses.map(p => p.harness)).toEqual(['codex'])
    // A group with no harness tasks is all group-wide work.
    expect(harnessSubsectionsOf([TIDY_SESSIONS], HARNESS_HEADS)).toEqual({ groupWide: [TIDY_SESSIONS], harnesses: [] })
  })

  it('reads again soon only while a newest run has not finished', () => {
    expect(backgroundWorkHasRunningRun(backgroundWorkFixture)).toBe(true)
    expect(backgroundWorkHasRunningRun({ tasks: [TIDY_SESSIONS, REMIND_ABOUT_TODOS, RECORD_USAGE], harnesses: [], principal_choices: [] })).toBe(false)
  })
})

describe('open and closed cards', () => {
  it('starts every card closed, and reads only a stored list of keys', () => {
    expect(parseOpenTaskKeys(null)).toEqual([])
    expect(parseOpenTaskKeys('["tidy_old_sessions","update_codex"]')).toEqual(['tidy_old_sessions', 'update_codex'])
    expect(parseOpenTaskKeys('not json')).toEqual([])
    expect(parseOpenTaskKeys('{"tidy_old_sessions":true}')).toEqual([])
    expect(parseOpenTaskKeys('["a",3,null,"b"]')).toEqual(['a', 'b'])
  })

  it('opens and closes one card without touching the others', () => {
    expect(withTaskOpen(['a', 'b'], 'c', true)).toEqual(['a', 'b', 'c'])
    expect(withTaskOpen(['a', 'b'], 'a', true)).toEqual(['b', 'a'])
    expect(withTaskOpen(['a', 'b'], 'a', false)).toEqual(['b'])
    expect(withTaskOpen([], 'a', false)).toEqual([])
  })

  it('names a card by #task-<key> in the address', () => {
    expect(taskAnchorId('update_codex')).toBe('task-update_codex')
    expect(taskKeyOfHash('#task-update_codex')).toBe('update_codex')
    expect(taskKeyOfHash('#task-a%20b')).toBe('a b')
    expect(taskKeyOfHash('#other')).toBeNull()
    expect(taskKeyOfHash('')).toBeNull()
  })

  it('keeps only the open keys of tasks the server still lists', () => {
    expect(openTaskKeysStillListed(['update_codex', 'gone_task', 'tidy_old_sessions'], backgroundWorkFixture)).toEqual(['update_codex', 'tidy_old_sessions'])
  })

  it('says, where a closed card shows its newest run, that a job has not run or that the work runs inside the server', () => {
    expect(noRunText(UPDATE_DEVIN)).toBe('no runs yet')
    expect(noRunText(SYNC_CODEX)).toBe('inside the server')
  })
})

describe('harness versions', () => {
  it('compares releases by their numbers, a pre-release before its release', () => {
    expect(compareReleases('0.177.1', '0.178.0')).toBeLessThan(0)
    expect(compareReleases('2.1.341', '2.1.341')).toBe(0)
    expect(compareReleases('2.10.0', '2.9.9')).toBeGreaterThan(0)
    expect(compareReleases('3000.17.16', '3000.17')).toBeGreaterThan(0)
    expect(compareReleases('0.178.0-alpha.2', '0.178.0')).toBeLessThan(0)
    expect(compareReleases('0.178.0', '0.178.0-alpha.2')).toBeGreaterThan(0)
  })

  it('calls a harness behind only when both versions are known and the installed one is older', () => {
    expect(HARNESS_HEADS.map(harnessVersionState)).toEqual(['current', 'behind', 'unknown'])
    expect(harnessVersionState({ ...HARNESS_HEADS[1], installed_version: '0.179.0' })).toBe('current')
  })

  it('names the installed version, or that it could not be read', () => {
    expect(HARNESS_HEADS.map(installedVersionText)).toEqual(['claude 2.1.341', 'codex 0.177.1', 'devin: version not read'])
    expect(installedVersionText({ harness: 'x', label: 'X', program: 'x' })).toBe('x: version not read yet')
    expect(installedVersionText({ harness: 'x', label: 'X' })).toBe('no program tracked')
  })

  it('names the newest release and when the updater saw it, or that it has not', () => {
    expect(newestVersionText(HARNESS_HEADS[0], NOW)).toBe('newest 2.1.341, checked 7h ago')
    expect(newestVersionText(HARNESS_HEADS[2], NOW)).toBe('newest release not checked yet')
    expect(newestVersionText({ harness: 'x', label: 'X' }, NOW)).toBe('')
  })
})

describe('the principal a task acts as', () => {
  it('PUTs the principal id to the task on the bridge', () => {
    expect(taskPrincipalWrite('/api/bridge', 'remind_about_todos', 'principal_000902')).toEqual({
      method: 'PUT', url: '/api/bridge/background-work/tasks/remind_about_todos/principal', body: { principal_id: 'principal_000902' },
    })
  })

  it('labels a principal by its name and id, or its id alone', () => {
    expect(principalLabel(SPARE_PRINCIPAL)).toBe('Spare service (principal_000902)')
    expect(principalLabel({ id: 'principal_000903', display_name: '' })).toBe('principal_000903')
  })

  it("offers the server's choices, with the current one chosen among them", () => {
    expect(principalOptionsOf(REMIND_ABOUT_TODOS, [WORKER_PRINCIPAL, SPARE_PRINCIPAL])).toEqual([
      { id: WORKER_PRINCIPAL.id, label: principalLabel(WORKER_PRINCIPAL), disabled: false },
      { id: SPARE_PRINCIPAL.id, label: principalLabel(SPARE_PRINCIPAL), disabled: false },
    ])
  })

  it('shows a principal that is not among the choices, and a task with none yet, as lines that cannot be picked', () => {
    expect(principalOptionsOf(REMIND_ABOUT_TODOS, [SPARE_PRINCIPAL])[0])
      .toEqual({ id: WORKER_PRINCIPAL.id, label: `${principalLabel(WORKER_PRINCIPAL)}, not one it can be given now`, disabled: true })
    expect(principalOptionsOf(REVIEW_TOOLS, [SPARE_PRINCIPAL])).toEqual([
      { id: '', label: 'a principal of its own, made at its first run', disabled: true },
      { id: SPARE_PRINCIPAL.id, label: principalLabel(SPARE_PRINCIPAL), disabled: false },
    ])
  })
})

describe('which control a card shows', () => {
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
    expect(answer.phase === 'loaded' && answer.view.tasks.length).toBe(18)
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
