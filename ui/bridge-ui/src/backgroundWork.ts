// The Background work page's pure rules: where it reads and writes, how tasks
// fall into groups and harness sections, which cards are open, which control a
// task's card shows, what each write sends, and the words it shows for a
// problem, a hold, a restart, a run and a harness's versions. The server's GET
// /background-work (internal/automation/backgroundwork/README.md) says
// everything the page draws; nothing here computes whether a task is on.
// Writes go to the record that owns each value: the scheduler's job routes for
// a job, PUT /settings/{key} for a setting, PUT
// /background-work/tasks/{key}/principal for the principal a task acts as.
// `components/BridgeBackgroundWork.tsx` draws the page.

import { readErrorBody } from '@kayushkin/chat-core'
import {
  GroupHarnesses, GroupModels, GroupProjectsAndWork, GroupRecords, GroupRepositories, GroupSessions, GroupUpkeep,
  KindContinuous, KindScheduled,
  SwitchedByModelRole, SwitchedByNothing, SwitchedBySchedulerJob, SwitchedBySetting,
  type Group, type HarnessView, type JobView, type PrincipalView, type RunView, type TaskView, type View,
} from '@kayushkin/background-work-types'
import {
  ServiceSettingValueTypeBoolean, ServiceSettingValueTypeModelRole,
  type ServiceSetting, type ServiceSettingUpdate,
} from '@kayushkin/llm-bridge-types'
import type { Run } from '@kayushkin/scheduler-types'
import { isJSONErrorEnvelope } from './machineStats'
import { roleOptions } from './modelRoles'
import { serviceSettingURL } from './serviceSettings'
import type { ModelStoreRoles } from './types-model-store'
import type { FetchFn } from './types'

// ── Where the page reads and writes ─────────────────────────────────────────

/** The bridge's own route, on `basePath`. */
export function backgroundWorkURL(basePath: string): string {
  return `${basePath}/background-work`
}

/** A scheduler job, on the host's `schedulerBasePath` (the bridge serves the
 *  scheduler at `/scheduler`, dash proxies it at `/api/bridge/scheduler`). */
export function schedulerJobURL(schedulerBasePath: string, jobId: number): string {
  return `${schedulerBasePath}/api/jobs/${jobId}`
}

/** The newest run of a job, with its output: the runs route answers newest
 *  first, so one is the newest. */
export function newestRunURL(schedulerBasePath: string, jobId: number): string {
  return `${schedulerJobURL(schedulerBasePath, jobId)}/runs?limit=1`
}

/** Why a job cannot be changed from this host, or null when it can. The page
 *  never guesses the scheduler's address from the bridge's. */
export function jobWritesUnavailableReason(schedulerBasePath: string): string | null {
  if (schedulerBasePath !== '') return null
  return 'This host does not reach the scheduler (schedulerBasePath is empty), so jobs cannot be switched, rescheduled or run from here.'
}

// ── Sections ────────────────────────────────────────────────────────────────

/** The page's name for each group the contract defines. */
const GROUP_LABELS: Readonly<Record<Group, string>> = {
  [GroupSessions]: 'Sessions',
  [GroupModels]: 'Models',
  [GroupProjectsAndWork]: 'Projects and work',
  [GroupUpkeep]: 'Upkeep',
  [GroupRecords]: 'Records',
  [GroupHarnesses]: 'Harnesses',
  [GroupRepositories]: 'Repository updates',
}

/** Repository cards use the same schedule and switch as other jobs. */
export function matchingRepositoryUpdates(tasks: TaskView[], query: string): TaskView[] {
  const term = query.trim().toLowerCase()
  return term ? tasks.filter(task => task.title.toLowerCase().includes(term)) : tasks
}

export function deployedRevisionText(task: TaskView): string {
  return task.deployed_commit ? `Deployed ${task.deployed_commit.slice(0, 9)}` : 'No deploy recorded'
}

/** Whether a group holds work done for each harness, which the settings
 *  frame labels "Per harness" rather than "Global". */
export function groupIsPerHarness(group: Group): boolean {
  return group === GroupHarnesses
}

/** The page's name for a group, or null for one the contract did not define
 *  when this page was built: the page then shows the group's key as sent. */
export function backgroundWorkGroupLabel(group: Group): string | null {
  return Object.hasOwn(GROUP_LABELS, group) ? GROUP_LABELS[group] : null
}

export interface BackgroundWorkSection {
  group: Group
  tasks: TaskView[]
}

/** The tasks by group, each group where its first task stands and each task in
 *  the server's order, which is the order the registry gives. */
export function backgroundWorkSections(view: View): BackgroundWorkSection[] {
  const sections: BackgroundWorkSection[] = []
  for (const task of view.tasks ?? []) {
    let section = sections.find(s => s.group === task.group)
    if (!section) {
      section = { group: task.group, tasks: [] }
      sections.push(section)
    }
    section.tasks.push(task)
  }
  return sections
}

/** A harness's part of a group: the head the server describes (null when it
 *  described none for a harness a task names), and its tasks in the server's
 *  order. */
export interface HarnessSubsection {
  harness: string
  head: HarnessView | null
  tasks: TaskView[]
}

/** A group's tasks split as the page draws them: the tasks of the whole
 *  group first, then a part per harness, in the order the server describes
 *  the harnesses, then any harness a task names that it did not describe. */
export function harnessSubsectionsOf(tasks: TaskView[], harnesses: HarnessView[]): { groupWide: TaskView[]; harnesses: HarnessSubsection[] } {
  const groupWide = tasks.filter(task => !task.harness)
  const subsections: HarnessSubsection[] = []
  for (const head of harnesses ?? []) {
    const own = tasks.filter(task => task.harness === head.harness)
    if (own.length > 0) subsections.push({ harness: head.harness, head, tasks: own })
  }
  for (const task of tasks) {
    if (!task.harness || subsections.some(subsection => subsection.harness === task.harness)) continue
    subsections.push({ harness: task.harness, head: null, tasks: tasks.filter(other => other.harness === task.harness) })
  }
  return { groupWide, harnesses: subsections }
}

/** Whether a task's newest run has not finished, so the page reads again
 *  soon to show how it ends. */
export function backgroundWorkHasRunningRun(view: View): boolean {
  return (view.tasks ?? []).some(task => task.last_run !== undefined && task.last_run !== null && !task.last_run.finished_at)
}

/** One line for the page's header: "14 tasks · 11 on · 2 with a problem". */
export function backgroundWorkSummary(view: View): string {
  return tasksSummary(view.tasks ?? [])
}

/** The same line for any set of tasks, such as one group's. */
export function tasksSummary(tasks: TaskView[]): string {
  const on = tasks.filter(task => task.enabled).length
  const withProblem = tasks.filter(task => (task.problem ?? '') !== '').length
  const parts = [`${tasks.length} ${tasks.length === 1 ? 'task' : 'tasks'}`, `${on} on`]
  if (withProblem > 0) parts.push(`${withProblem} with a problem`)
  return parts.join(' · ')
}

// ── Open and closed cards ───────────────────────────────────────────────────

/** Where this browser keeps which cards are open: a JSON list of task keys.
 *  Every card starts closed. */
export const OPEN_TASKS_STORAGE_KEY = 'background-work:open-tasks'

/** The keys a stored value names, or none for a value that is not a list of
 *  strings, which is then written over at the next change. */
export function parseOpenTaskKeys(stored: string | null): string[] {
  if (stored === null) return []
  try {
    const parsed: unknown = JSON.parse(stored)
    return Array.isArray(parsed) ? parsed.filter((key): key is string => typeof key === 'string') : []
  } catch {
    return []
  }
}

/** The open keys after a card is opened or closed. */
export function withTaskOpen(open: readonly string[], key: string, opened: boolean): string[] {
  const without = open.filter(other => other !== key)
  return opened ? [...without, key] : without
}

/** The id a card's anchor carries, so `#task-<key>` in the address opens it. */
export function taskAnchorId(key: string): string {
  return `task-${key}`
}

/** The task key an address's hash names, or null. */
export function taskKeyOfHash(hash: string): string | null {
  const match = /^#task-(.+)$/.exec(hash)
  return match ? decodeURIComponent(match[1]) : null
}

/** The open keys worth keeping: those of tasks the server still lists, so a
 *  task that went away does not stay in this browser for good. */
export function openTaskKeysStillListed(open: readonly string[], view: View): string[] {
  const listed = new Set((view.tasks ?? []).map(task => task.key))
  return open.filter(key => listed.has(key))
}

// ── Harness versions ────────────────────────────────────────────────────────

/** Whether the installed program is behind the newest release its updater
 *  saw: `behind` when both are known and the installed one is older,
 *  `current` when it is not, `unknown` otherwise. Releases compare by their
 *  dotted numbers. */
export type HarnessVersionState = 'current' | 'behind' | 'unknown'

export function harnessVersionState(head: HarnessView): HarnessVersionState {
  const installed = head.installed_version ?? ''
  const newest = head.newest_version ?? ''
  if (installed === '' || newest === '') return 'unknown'
  return compareReleases(installed, newest) < 0 ? 'behind' : 'current'
}

/** Compares two release numbers part by part, as numbers; a release with a
 *  suffix after the same numbers (2.0.0-beta.1) comes before the one with none. */
export function compareReleases(left: string, right: string): number {
  const parts = (release: string) => {
    const [numbers, ...suffix] = release.split(/[-+]/)
    return { numbers: numbers.split('.').map(part => Number.parseInt(part, 10) || 0), suffix: suffix.join('-') }
  }
  const a = parts(left)
  const b = parts(right)
  for (let index = 0; index < Math.max(a.numbers.length, b.numbers.length); index++) {
    const difference = (a.numbers[index] ?? 0) - (b.numbers[index] ?? 0)
    if (difference !== 0) return difference
  }
  if (a.suffix === b.suffix) return 0
  if (a.suffix === '') return 1
  if (b.suffix === '') return -1
  return a.suffix < b.suffix ? -1 : 1
}

/** The installed version in a few words: "claude 2.1.341", or why it could
 *  not be read, or that this harness has no program the page tracks. */
export function installedVersionText(head: HarnessView): string {
  if (!head.program) return 'no program tracked'
  if (head.installed_version) return `${head.program} ${head.installed_version}`
  if (head.installed_version_error) return `${head.program}: version not read`
  return `${head.program}: version not read yet`
}

/** The newest release in a few words: "newest 2.1.341, checked 3h ago", or
 *  that the updater has not seen one. */
export function newestVersionText(head: HarnessView, nowMilliseconds: number): string {
  if (!head.newest_version) return head.program ? 'newest release not checked yet' : ''
  const checked = head.newest_version_checked_at ? relativeTimeText(head.newest_version_checked_at, nowMilliseconds) : ''
  return checked === '' ? `newest ${head.newest_version}` : `newest ${head.newest_version}, checked ${checked}`
}

// ── The principal a task acts as ────────────────────────────────────────────

/** `PUT /background-work/tasks/{key}/principal {"principal_id"}` on the
 *  bridge: the task acts as that principal from its next run. */
export function taskPrincipalWrite(basePath: string, taskKey: string, principalId: string): BackgroundWorkWrite {
  return { method: 'PUT', url: `${basePath}/background-work/tasks/${encodeURIComponent(taskKey)}/principal`, body: { principal_id: principalId } }
}

/** One option of a task's principal picker. */
export interface PrincipalOption {
  id: string
  label: string
  /** An option that only shows what the task has now and cannot be picked. */
  disabled: boolean
}

/** A principal in a word or two: its name with its id, or its id alone when
 *  principal-store gave it no name. */
export function principalLabel(principal: PrincipalView): string {
  return principal.display_name ? `${principal.display_name} (${principal.id})` : principal.id
}

/** The picker's options: the server's choices, with the principal the task
 *  acts as first when it is not among them, so the picker shows it; and, for
 *  a task with none yet, a first line saying its first run makes one. */
export function principalOptionsOf(task: TaskView, choices: PrincipalView[]): PrincipalOption[] {
  const options: PrincipalOption[] = []
  const current = task.principal ?? null
  if (!current) {
    options.push({ id: '', label: 'a principal of its own, made at its first run', disabled: true })
  } else if (!choices.some(choice => choice.id === current.id)) {
    options.push({ id: current.id, label: `${principalLabel(current)}, not one it can be given now`, disabled: true })
  }
  for (const choice of choices) options.push({ id: choice.id, label: principalLabel(choice), disabled: false })
  return options
}

// ── The switch ──────────────────────────────────────────────────────────────

/** The control a row draws to turn its task on and off, by `switched_by`:
 *  - `job`: an on/off switch that PATCHes the built-in job;
 *  - `setting`: an on/off switch that PUTs the boolean setting;
 *  - `model_role`: the role picker is the switch, with Off first;
 *  - `always`: no switch, a note that it cannot be switched off here;
 *  - `none`: no switch, and the reason, for a row the page cannot switch as
 *    the server described it. */
export type TaskSwitch =
  | { control: 'job'; jobId: number; on: boolean }
  | { control: 'setting'; setting: ServiceSetting; on: boolean }
  | { control: 'model_role'; setting: ServiceSetting; on: boolean }
  | { control: 'always' }
  | { control: 'none'; reason: string }

export function taskSwitchOf(task: TaskView): TaskSwitch {
  switch (task.switched_by) {
    case SwitchedBySchedulerJob:
      if (!task.job) return { control: 'none', reason: 'This task has no job yet, so there is nothing to switch.' }
      return { control: 'job', jobId: task.job.id, on: task.enabled }
    case SwitchedBySetting:
    case SwitchedByModelRole: {
      const byRole = task.switched_by === SwitchedByModelRole
      const key = task.enabled_setting_key ?? ''
      if (key === '') return { control: 'none', reason: `The server says a ${byRole ? 'model role' : 'setting'} switches this task but names none.` }
      const setting = (task.settings ?? []).find(s => s.key === key)
      if (!setting) return { control: 'none', reason: `The server says ${key} switches this task but did not describe that setting.` }
      const wanted = byRole ? ServiceSettingValueTypeModelRole : ServiceSettingValueTypeBoolean
      if (setting.value_type !== wanted) {
        return { control: 'none', reason: `${key} switches this task, but it holds a ${setting.value_type}, not a ${wanted}.` }
      }
      return byRole ? { control: 'model_role', setting, on: task.enabled } : { control: 'setting', setting, on: task.enabled }
    }
    case SwitchedByNothing:
      return { control: 'always' }
    default:
      return { control: 'none', reason: `The server says "${task.switched_by}" switches this task, which this page does not know.` }
  }
}

export const ALWAYS_ON_TEXT = 'Always on: this cannot be switched off here.'

/** Why the switch cannot be moved from here, or null when it can: a setting
 *  read from the environment, or a job on a host that does not reach the
 *  scheduler. */
export function taskSwitchLockedReason(taskSwitch: TaskSwitch, schedulerBasePath: string): string | null {
  switch (taskSwitch.control) {
    case 'job':
      return jobWritesUnavailableReason(schedulerBasePath)
    case 'setting':
    case 'model_role':
      return settingLockedReason(taskSwitch.setting)
    default:
      return null
  }
}

/** Why a setting cannot be changed here, or null when it can. */
export function settingLockedReason(setting: ServiceSetting): string | null {
  if (setting.editable) return null
  return `${setting.key} is read from ${setting.environment_variable} where the server is started, so it cannot be changed here.`
}

/** The settings a row lists under its task: every one the server sent but the
 *  one the switch already draws. */
export function rowSettingsOf(task: TaskView): ServiceSetting[] {
  const taskSwitch = taskSwitchOf(task)
  const drawnBySwitch = taskSwitch.control === 'setting' || taskSwitch.control === 'model_role' ? taskSwitch.setting.key : null
  return (task.settings ?? []).filter(setting => setting.key !== drawnBySwitch)
}

/** One option of the role picker that switches a task. */
export interface SwitchRoleOption {
  /** The value the write sends: '' is Off. */
  role: string
  label: string
}

/** The role picker that is a task's switch: Off first, then model-store's
 *  roles with the models each holds. While the roles cannot be read, Off and
 *  the role in force are still offered, so a task can be switched off without
 *  model-store. */
export function modelRoleSwitchOptions(roles: ModelStoreRoles | null, current: string): SwitchRoleOption[] {
  const off: SwitchRoleOption = { role: '', label: 'Off' }
  if (roles) return [off, ...roleOptions(roles, current).map(option => ({ role: option.role, label: option.label }))]
  return current === '' ? [off] : [off, { role: current, label: current }]
}

// ── Writes ──────────────────────────────────────────────────────────────────

/** One write the page sends. `body` is null for a write with no body. */
export interface BackgroundWorkWrite {
  method: 'PATCH' | 'PUT' | 'POST'
  url: string
  body: unknown
}

/** The scheduler's PATCH takes any of a job's fields; the page sends only the
 *  one it changes. */
export function jobEnabledWrite(schedulerBasePath: string, jobId: number, on: boolean): BackgroundWorkWrite {
  return { method: 'PATCH', url: schedulerJobURL(schedulerBasePath, jobId), body: { enabled: on } }
}

/** A new cron line, without the spaces around it. The scheduler checks it and
 *  refuses one it cannot run. */
export function jobScheduleWrite(schedulerBasePath: string, jobId: number, schedule: string): BackgroundWorkWrite {
  return { method: 'PATCH', url: schedulerJobURL(schedulerBasePath, jobId), body: { schedule: schedule.trim() } }
}

export function jobRunNowWrite(schedulerBasePath: string, jobId: number): BackgroundWorkWrite {
  return { method: 'POST', url: `${schedulerJobURL(schedulerBasePath, jobId)}/run`, body: null }
}

/** `PUT /settings/{key} {"value"}` on the bridge, as the Service settings page
 *  sends it. */
export function settingWrite(basePath: string, key: string, value: string): BackgroundWorkWrite {
  const body: ServiceSettingUpdate = { value }
  return { method: 'PUT', url: serviceSettingURL(basePath, key), body }
}

/** What flipping an on/off switch sends: the job's `enabled`, or the boolean
 *  setting as `true` or `false`. A role switch is set with `roleSwitchWrite`,
 *  and the other controls have no switch, so they answer null. */
export function switchWrite(taskSwitch: TaskSwitch, on: boolean, paths: { basePath: string; schedulerBasePath: string }): BackgroundWorkWrite | null {
  switch (taskSwitch.control) {
    case 'job':
      return jobEnabledWrite(paths.schedulerBasePath, taskSwitch.jobId, on)
    case 'setting':
      return settingWrite(paths.basePath, taskSwitch.setting.key, on ? 'true' : 'false')
    default:
      return null
  }
}

/** What picking a role in a role switch sends: the role, or '' for Off, which
 *  the bridge stores as no role and the task reads as switched off. */
export function roleSwitchWrite(basePath: string, setting: ServiceSetting, role: string): BackgroundWorkWrite {
  return settingWrite(basePath, setting.key, role)
}

/** Whether the schedule box holds a change worth saving. */
export function scheduleDraftChanged(job: JobView, draft: string): boolean {
  const schedule = draft.trim()
  return schedule !== '' && schedule !== job.schedule
}

export type WriteResult = { ok: true } | { ok: false; error: string }

/** The text a refused request shows: the method, the address and the status,
 *  then the server's own answer as it came. */
export function refusalText(method: string, url: string, status: number, body: string): string {
  const answer = body.trim()
  return answer === '' ? `${method} ${url} → ${status}` : `${method} ${url} → ${status}: ${answer}`
}

export async function sendBackgroundWorkWrite(fetchFn: FetchFn, write: BackgroundWorkWrite): Promise<WriteResult> {
  try {
    const res = await fetchFn(write.url, write.body === null
      ? { method: write.method }
      : { method: write.method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(write.body) })
    if (!res.ok) return { ok: false, error: refusalText(write.method, write.url, res.status, await readErrorBody(res)) }
    return { ok: true }
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) }
  }
}

// ── Reads ───────────────────────────────────────────────────────────────────

/** What `GET /background-work` came to. `not_served` is a server built before
 *  background work: the router's plain-text 404. A 404 in the bridge's JSON
 *  error envelope is a refusal from a server that has the route, and an error. */
export type BackgroundWorkAnswer =
  | { phase: 'loaded'; view: View }
  | { phase: 'not_served' }
  | { phase: 'failed'; error: string }

export const BACKGROUND_WORK_NOT_SERVED_TEXT = 'This server does not list its background work: it runs a build from before GET /background-work was added.'

export async function fetchBackgroundWork(fetchFn: FetchFn, basePath: string): Promise<BackgroundWorkAnswer> {
  const url = backgroundWorkURL(basePath)
  try {
    const res = await fetchFn(url)
    if (!res.ok) {
      const body = await readErrorBody(res)
      if (res.status === 404 && !isJSONErrorEnvelope(res.headers.get('content-type') ?? '', body)) return { phase: 'not_served' }
      return { phase: 'failed', error: refusalText('GET', url, res.status, body) }
    }
    const view = await res.json() as View
    if (!view || !Array.isArray(view.tasks)) return { phase: 'failed', error: `GET ${url} answered something other than a list of tasks.` }
    return { phase: 'loaded', view }
  } catch (err) {
    return { phase: 'failed', error: err instanceof Error ? err.message : String(err) }
  }
}

/** The newest run of a job with its output, or null when it has none. */
export async function fetchNewestRun(fetchFn: FetchFn, schedulerBasePath: string, jobId: number):
  Promise<{ ok: true; run: Run | null } | { ok: false; error: string }> {
  const url = newestRunURL(schedulerBasePath, jobId)
  try {
    const res = await fetchFn(url)
    if (!res.ok) return { ok: false, error: refusalText('GET', url, res.status, await readErrorBody(res)) }
    const runs = await res.json() as Run[]
    if (!Array.isArray(runs)) return { ok: false, error: `GET ${url} answered something other than a list of runs.` }
    return { ok: true, run: runs[0] ?? null }
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) }
  }
}

// ── Words ───────────────────────────────────────────────────────────────────

/** How a task runs, in a word or two: a job on a schedule, or work inside
 *  the server. */
export function taskKindText(task: TaskView): string {
  if (task.kind === KindScheduled) return 'scheduled'
  if (task.kind === KindContinuous) return 'inside the server'
  return task.kind
}

/** What a closed card says where a task with no run shows its newest one:
 *  that a scheduled task has not run, or that the work runs inside the server. */
export function noRunText(task: TaskView): string {
  return task.kind === KindScheduled ? 'no runs yet' : taskKindText(task)
}

export const APPLIES_AT_RESTART_TEXT = 'takes effect at the next restart'

/** The note beside a task whose setting is read when the server starts, or
 *  empty for one that reads it each time. */
export function appliesAtRestartText(task: TaskView): string {
  return task.applies_at_restart ? APPLIES_AT_RESTART_TEXT : ''
}

/** Why the row cannot work as shown, in the server's words, or empty. */
export function taskProblemText(task: TaskView): string {
  return (task.problem ?? '').trim()
}

/** A hold still in force, or null: a hold whose time has passed holds nothing. */
export function heldUntil(job: JobView, nowMilliseconds: number): string | null {
  if (!job.hold_until) return null
  const until = Date.parse(job.hold_until)
  return Number.isNaN(until) || until <= nowMilliseconds ? null : job.hold_until
}

/** "in 55m", "3h ago", "just now": how far a moment is from now. Empty for a
 *  time that cannot be read, so the page draws nothing rather than NaN. */
export function relativeTimeText(iso: string, nowMilliseconds: number): string {
  const then = Date.parse(iso)
  if (Number.isNaN(then)) return ''
  const seconds = Math.round((then - nowMilliseconds) / 1000)
  const size = Math.abs(seconds)
  if (size < 60) return 'just now'
  const minutes = Math.floor(size / 60)
  const hours = Math.floor(minutes / 60)
  const days = Math.floor(hours / 24)
  const span = days > 0 ? `${days}d` : hours > 0 ? `${hours}h` : `${minutes}m`
  return seconds > 0 ? `in ${span}` : `${span} ago`
}

/** The newest run in a few words: "success 3h ago", "running, started 2m ago". */
export function lastRunText(run: RunView, nowMilliseconds: number): string {
  const when = relativeTimeText(run.started_at, nowMilliseconds)
  if (!run.finished_at) return when === '' ? `${run.status}` : `${run.status}, started ${when}`
  return when === '' ? run.status : `${run.status} ${when}`
}

/** What the output panel shows for a run: its output, or a line saying it
 *  wrote none. */
export function runOutputText(run: Run): string {
  return run.output === '' ? '(this run wrote no output)' : run.output
}
