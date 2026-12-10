import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import type { JobView, RunView, TaskView, View } from '@kayushkin/background-work-types'
import type { ServiceSetting } from '@kayushkin/llm-bridge-types'
import type { Run } from '@kayushkin/scheduler-types'
import { useBridgeConfig } from '../context'
import { bridgePageAvailableWithoutShellFlags } from '../pageAvailability'
import {
  ALWAYS_ON_TEXT, BACKGROUND_WORK_NOT_SERVED_TEXT, appliesAtRestartText, backgroundWorkGroupLabel,
  backgroundWorkHasRunningRun, backgroundWorkSections, backgroundWorkSummary, descriptionLead, fetchBackgroundWork,
  fetchNewestRun, heldUntil, jobRunNowWrite, jobScheduleWrite, jobWritesUnavailableReason, lastRunText,
  modelRoleSwitchOptions, relativeTimeText, roleSwitchWrite, rowSettingsOf, runOutputText, scheduleDraftChanged,
  sendBackgroundWorkWrite, settingLockedReason, settingWrite, switchWrite, taskKindText, taskProblemText,
  taskSwitchLockedReason, taskSwitchOf, type BackgroundWorkWrite, type TaskSwitch,
} from '../backgroundWork'
import { isModelRoleSetting, roleOptions } from '../modelRoles'
import { jobRunTone } from '../referenceStickers'
import { tooltip } from '../tooltip'
import { useModelStoreRoles, type ModelStoreRolesState } from '../useModelStoreRoles'
import { RoleModelsNote, ServiceSettingRow } from './BridgeServiceSettings'
import { SettingsSection } from './settings/SettingsSection'

/** How often the page reads again while a run it shows has not finished. */
const RUNNING_RUN_REREAD_MILLISECONDS = 5_000
/** How often the "in 55m" and "3h ago" words move on. */
const CLOCK_TICK_MILLISECONDS = 30_000

/** One write from a row: sends it, then the page reads GET /background-work
 *  again, and answers the server's refusal or null. */
type SendWrite = (write: BackgroundWorkWrite) => Promise<string | null>

const absoluteTimeFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

function absoluteTimeText(iso: string): string {
  const time = Date.parse(iso)
  return Number.isNaN(time) ? iso : absoluteTimeFormat.format(new Date(time))
}

/** Background work: everything this server does on its own, from its
 *  `GET /background-work`. A section per group, a row per task with its
 *  switch, a scheduled task's schedule, next run, newest run and output, and
 *  the settings it reads, model roles among them. Every write goes to the
 *  record that owns it — the scheduler's job, or the bridge's setting — and
 *  the page then reads the route again and draws what the server answers.
 *  Rules in `src/backgroundWork.ts`. */
export function BridgeBackgroundWork() {
  const config = useBridgeConfig()
  const { fetch: apiFetch, basePath, routes } = config
  const modelsPage = bridgePageAvailableWithoutShellFlags('models', config) ? routes.models : ''
  const [view, setView] = useState<View | null>(null)
  const [notServed, setNotServed] = useState(false)
  const [readError, setReadError] = useState<string | null>(null)
  const [reading, setReading] = useState(true)
  const [now, setNow] = useState(() => Date.now())
  const { state: roles } = useModelStoreRoles()

  const reload = useCallback(async () => {
    setReading(true)
    const answer = await fetchBackgroundWork(apiFetch, basePath)
    setReading(false)
    setNow(Date.now())
    if (answer.phase === 'loaded') {
      setView(answer.view)
      setNotServed(false)
      setReadError(null)
    } else if (answer.phase === 'not_served') {
      setView(null)
      setNotServed(true)
      setReadError(null)
    } else {
      // Keep the rows last read, so a failed re-read after a write does not
      // empty the page; the error says they may be out of date.
      setReadError(answer.error)
    }
  }, [apiFetch, basePath])

  useEffect(() => { void reload() }, [reload])

  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), CLOCK_TICK_MILLISECONDS)
    return () => clearInterval(timer)
  }, [])

  const runRunning = view !== null && backgroundWorkHasRunningRun(view)
  useEffect(() => {
    if (!runRunning) return
    const timer = setInterval(() => { void reload() }, RUNNING_RUN_REREAD_MILLISECONDS)
    return () => clearInterval(timer)
  }, [runRunning, reload])

  const send = useCallback<SendWrite>(async write => {
    const result = await sendBackgroundWorkWrite(apiFetch, write)
    await reload()
    return result.ok ? null : result.error
  }, [apiFetch, reload])

  return (
    <div className="bh-container bss-sections bbw-page">
      <header>
        <h2 className="bh-title">Background work</h2>
        <p className="bh-subtitle">
          Everything this server does on its own: jobs it runs on a schedule, and passes that run inside it. Switch each one
          on or off, change a job&apos;s schedule or run it now, and choose the model role a task calls. After every change
          the page shows what the server answers.
          {modelsPage && <> A model role names an ordered list of models; <Link className="bbw-models-link" to={modelsPage}>the Models page</Link> changes which models each role holds.</>}
        </p>
        <div className="bbw-toolbar">
          {view && <span className="bss-help">{backgroundWorkSummary(view)}</span>}
          <button type="button" className="bp-cancel" disabled={reading} onClick={() => { void reload() }}>
            {reading ? 'Reading…' : 'Refresh'}
          </button>
        </div>
      </header>
      {readError && (
        <div className="bridge-error bss-error">
          {view ? `Could not read the background work again, so the rows below may be out of date. ${readError}` : readError}
        </div>
      )}
      {notServed && <p className="bss-help">{BACKGROUND_WORK_NOT_SERVED_TEXT}</p>}
      {!view && !notServed && !readError && <p className="bss-help bc-delayed-loading-message">Reading the background work…</p>}
      {view && view.tasks.length === 0 && <p className="bss-help">The server lists no background work.</p>}
      {view && backgroundWorkSections(view).map(section => {
        const label = backgroundWorkGroupLabel(section.group)
        return (
          <SettingsSection key={section.group} id={`background-work:${section.group}`} title={label ?? section.group} scope="global"
            badges={label === null ? <span className="bh-flag bh-flag-warn" {...tooltip('The server sent a group this page has no name for; it is shown by its key.')}>unnamed group</span> : undefined}>
            <ul className="bh-list">
              {section.tasks.map(task => <BackgroundWorkTaskRow key={task.key} task={task} roles={roles} now={now} send={send} />)}
            </ul>
          </SettingsSection>
        )
      })}
    </div>
  )
}

/** One task: its switch, title and flags, its problem, its description, its
 *  role pickers, its job and the settings it reads. Exported for the render
 *  check. */
export function BackgroundWorkTaskRow({ task, roles, now, send }: { task: TaskView; roles: ModelStoreRolesState; now: number; send: SendWrite }) {
  const config = useBridgeConfig()
  const { basePath, schedulerBasePath, routes } = config
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [wholeDescription, setWholeDescription] = useState(false)
  const [outputOpen, setOutputOpen] = useState(false)

  const taskSwitch = taskSwitchOf(task)
  const switchLocked = taskSwitchLockedReason(taskSwitch, schedulerBasePath)
  const problem = taskProblemText(task)
  const restart = appliesAtRestartText(task)
  const { lead, more } = descriptionLead(task.description)
  const settings = rowSettingsOf(task)
  const roleSettings = settings.filter(isModelRoleSetting)
  const otherSettings = settings.filter(setting => !isModelRoleSetting(setting))
  const modelsPage = bridgePageAvailableWithoutShellFlags('models', config) ? routes.models : ''
  const job = task.job ?? null
  const held = job ? heldUntil(job, now) : null

  const write = async (pending: BackgroundWorkWrite | null) => {
    if (!pending) return
    setBusy(true)
    const refusal = await send(pending)
    setBusy(false)
    setError(refusal)
  }
  const saveSetting = (key: string, value: string) => send(settingWrite(basePath, key, value))

  return (
    <li className={`bh-row bbw-task ${task.enabled ? '' : 'bbw-task-off'}`} data-task-key={task.key} data-enabled={task.enabled ? 'true' : 'false'}>
      <div className="bh-row-head">
        <SwitchHead taskSwitch={taskSwitch} title={task.title} locked={switchLocked} busy={busy}
          onSwitch={on => { void write(switchWrite(taskSwitch, on, { basePath, schedulerBasePath })) }} />
        <span className="bh-event">{task.title}</span>
        <span className="bh-flag">{taskKindText(task)}</span>
        {held && <span className="bh-flag bh-flag-warn">held until {absoluteTimeText(held)}</span>}
        {restart && <span className="bh-flag bh-flag-warn">{restart}</span>}
      </div>
      {problem && <div className="bbw-problem" role="alert"><strong>Problem:</strong> {problem}</div>}
      <p className="bss-help bbw-description">
        {wholeDescription ? task.description.trim() : lead}
        {more && (
          <button type="button" className="bbw-more" aria-expanded={wholeDescription} onClick={() => setWholeDescription(v => !v)}>
            {wholeDescription ? 'less' : 'more'}
          </button>
        )}
      </p>
      <SwitchNote taskSwitch={taskSwitch} locked={switchLocked} />
      {taskSwitch.control === 'model_role' && (
        <RolePicker setting={taskSwitch.setting} offersOff roles={roles} busy={busy} modelsPage={modelsPage}
          onPick={role => { void write(roleSwitchWrite(basePath, taskSwitch.setting, role)) }} />
      )}
      {roleSettings.map(setting => (
        <RolePicker key={setting.key} setting={setting} offersOff={false} roles={roles} busy={busy} modelsPage={modelsPage}
          onPick={role => { void write(settingWrite(basePath, setting.key, role)) }} />
      ))}
      {job && (
        <JobLine job={job} lastRun={task.last_run ?? null} now={now} busy={busy} outputOpen={outputOpen}
          onToggleOutput={() => setOutputOpen(v => !v)}
          onRunNow={() => { void write(jobRunNowWrite(schedulerBasePath, job.id)) }}
          onSaveSchedule={schedule => write(jobScheduleWrite(schedulerBasePath, job.id, schedule))} />
      )}
      {job && outputOpen && (
        <NewestRunOutput jobId={job.id} lastRunId={task.last_run?.id ?? null} lastRunFinished={task.last_run?.finished_at ?? null} />
      )}
      {otherSettings.length > 0 && (
        <ul className="bh-list bbw-settings">
          {otherSettings.map(setting => <ServiceSettingRow key={setting.key} setting={setting} roles={roles} onSave={saveSetting} />)}
        </ul>
      )}
      {error && <div className="bridge-error bss-error">{error}</div>}
    </li>
  )
}

/** The front of a row: an on/off switch for a job or a boolean setting, or
 *  the task's state in a word when its switch is a role picker, it cannot be
 *  switched, or the page cannot switch it. */
function SwitchHead({ taskSwitch, title, locked, busy, onSwitch }: {
  taskSwitch: TaskSwitch
  title: string
  locked: string | null
  busy: boolean
  onSwitch: (on: boolean) => void
}) {
  switch (taskSwitch.control) {
    case 'job':
    case 'setting':
      return (
        <label className="bks-check bbw-switch" {...tooltip(locked)}>
          <input type="checkbox" role="switch" aria-label={`${title}: ${taskSwitch.on ? 'on' : 'off'}`}
            checked={taskSwitch.on} disabled={busy || locked !== null} onChange={e => onSwitch(e.target.checked)} />
          <span className={`bbw-state bbw-state-${taskSwitch.on ? 'on' : 'off'}`}>{taskSwitch.on ? 'On' : 'Off'}</span>
        </label>
      )
    case 'model_role':
      return <span className={`bbw-state bbw-state-${taskSwitch.on ? 'on' : 'off'}`}>{taskSwitch.on ? 'On' : 'Off'}</span>
    case 'always':
      return <span className="bbw-state bbw-state-on">Always on</span>
    case 'none':
      return <span className="bbw-state bbw-state-unknown">No switch</span>
  }
}

/** What the switch cannot do, in a sentence: a task that is always on, one the
 *  page cannot switch as the server described it, or a switch locked here. */
function SwitchNote({ taskSwitch, locked }: { taskSwitch: TaskSwitch; locked: string | null }) {
  if (taskSwitch.control === 'always') return <p className="bss-help">{ALWAYS_ON_TEXT}</p>
  if (taskSwitch.control === 'none') return <p className="bss-help bbw-warning">{taskSwitch.reason}</p>
  if (locked) return <p className="bss-help bbw-warning">{locked}</p>
  return null
}

/** A role picker that writes on pick. Its options are the Service settings
 *  page's, each role with the models it holds, so the role in force shows its
 *  models beside its name; where no picker can be drawn, the role is shown
 *  with its models as a note. As a task's switch it offers Off first and is
 *  labeled "Model role"; otherwise it is labeled with the setting's key. A
 *  setting read from the environment shows its role and why it cannot be
 *  changed. */
function RolePicker({ setting, offersOff, roles, busy, modelsPage, onPick }: {
  setting: ServiceSetting
  offersOff: boolean
  roles: ModelStoreRolesState
  busy: boolean
  modelsPage: string
  onPick: (role: string) => void
}) {
  const locked = settingLockedReason(setting)
  const role = setting.value
  const shown = <code className={role === '' ? 'bsv-unset' : ''}>{role === '' ? (offersOff ? 'off' : 'not set') : role}</code>
  let picker = shown
  let pickerShowsModels = false
  if (!locked && offersOff) {
    const options = modelRoleSwitchOptions(roles.phase === 'loaded' ? roles.roles : null, role)
    pickerShowsModels = roles.phase === 'loaded'
    picker = (
      <select aria-label={`Model role for this task, ${setting.key}; Off switches it off`} value={role} disabled={busy} onChange={e => onPick(e.target.value)}>
        {options.map(option => <option key={option.role} value={option.role}>{option.label}</option>)}
      </select>
    )
  } else if (!locked && roles.phase === 'loaded') {
    pickerShowsModels = true
    picker = (
      <select aria-label={`Model role for ${setting.key}`} value={role} disabled={busy} onChange={e => onPick(e.target.value)}>
        {role === '' && <option value="" disabled>choose a role</option>}
        {roleOptions(roles.roles, role).map(option => <option key={option.role} value={option.role}>{option.label}</option>)}
      </select>
    )
  }
  return (
    <div className="bbw-line bbw-role" data-setting-key={setting.key}>
      {offersOff
        ? <span className="bbw-role-label" {...tooltip(`${setting.key}: ${setting.description}`)}>Model role</span>
        : <span className="bbw-role-label bbw-role-label-key" {...tooltip(setting.description)}>{setting.key}</span>}
      {picker}
      {role !== '' && !pickerShowsModels && <RoleModelsNote role={role} roles={roles} />}
      {roles.phase === 'loading' && !locked && <span className="bss-help bc-delayed-loading-message">reading model-store roles…</span>}
      {roles.phase === 'failed' && role === '' && <span className="bss-error">{roles.error}</span>}
      {locked && <span className="bss-help">{locked}</span>}
      {modelsPage && role !== '' && <Link className="bbw-models-link" to={modelsPage}>change its models</Link>}
    </div>
  )
}

/** A scheduled task's job: its cron line with Save, its next run, its newest
 *  run, Run now and the output toggle. */
function JobLine({ job, lastRun, now, busy, outputOpen, onToggleOutput, onRunNow, onSaveSchedule }: {
  job: JobView
  lastRun: RunView | null
  now: number
  busy: boolean
  outputOpen: boolean
  onToggleOutput: () => void
  onRunNow: () => void
  onSaveSchedule: (schedule: string) => Promise<void>
}) {
  const { schedulerBasePath } = useBridgeConfig()
  const unavailable = jobWritesUnavailableReason(schedulerBasePath)
  const nextRun = job.next_run_at ? relativeTimeText(job.next_run_at, now) : ''
  return (
    <div className="bbw-line bbw-job">
      {/* Keyed by the schedule in force, so the box starts again from what the
          server answers after a save. */}
      <ScheduleEditor key={`${job.id}:${job.schedule}`} job={job} disabled={busy || unavailable !== null} onSave={onSaveSchedule} />
      {nextRun && job.next_run_at && <span className="bss-help" {...tooltip(absoluteTimeText(job.next_run_at))}>next run {nextRun}</span>}
      {lastRun
        ? (
          <span className={`bbw-run bbw-run-${jobRunTone(lastRun.status)}`} {...tooltip(`Run ${lastRun.id}, started ${absoluteTimeText(lastRun.started_at)}${lastRun.finished_at ? `, finished ${absoluteTimeText(lastRun.finished_at)}` : ''}`)}>
            last run: {lastRunText(lastRun, now)}
          </span>
        )
        : <span className="bss-help">no runs yet</span>}
      <span className="bbw-line-actions">
        <button type="button" className="bp-cancel" disabled={busy || unavailable !== null} onClick={onRunNow}>Run now</button>
        <button type="button" className="bp-cancel" aria-expanded={outputOpen} disabled={unavailable !== null} onClick={onToggleOutput}>
          {outputOpen ? 'Hide output' : 'Show output'}
        </button>
      </span>
    </div>
  )
}

function ScheduleEditor({ job, disabled, onSave }: { job: JobView; disabled: boolean; onSave: (schedule: string) => Promise<void> }) {
  const [draft, setDraft] = useState(job.schedule)
  const changed = scheduleDraftChanged(job, draft)
  const save = () => { if (changed) void onSave(draft) }
  return (
    <span className="bbw-schedule">
      <label>
        <span className="bbw-role-label">Schedule</span>{' '}
        <input aria-label="Cron schedule" value={draft} spellCheck={false} disabled={disabled}
          onChange={e => setDraft(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') save() }} />
      </label>
      {changed && <button type="button" className="bi-save-btn" disabled={disabled} onClick={save}>Save</button>}
    </span>
  )
}

type NewestRunState = { phase: 'loading' } | { phase: 'loaded'; run: Run | null } | { phase: 'failed'; error: string }

/** The newest run's output, read from the scheduler's runs route when the
 *  panel opens and again when the row's newest run changes or finishes. */
function NewestRunOutput({ jobId, lastRunId, lastRunFinished }: { jobId: number; lastRunId: number | null; lastRunFinished: string | null }) {
  const { fetch: apiFetch, schedulerBasePath } = useBridgeConfig()
  const [state, setState] = useState<NewestRunState>({ phase: 'loading' })

  useEffect(() => {
    let canceled = false
    void fetchNewestRun(apiFetch, schedulerBasePath, jobId).then(answer => {
      if (canceled) return
      setState(answer.ok ? { phase: 'loaded', run: answer.run } : { phase: 'failed', error: answer.error })
    })
    return () => { canceled = true }
  }, [apiFetch, schedulerBasePath, jobId, lastRunId, lastRunFinished])

  if (state.phase === 'loading') return <p className="bss-help bc-delayed-loading-message">Reading the newest run…</p>
  if (state.phase === 'failed') return <div className="bridge-error bss-error">{state.error}</div>
  if (!state.run) return <p className="bss-help">This job has not run yet.</p>
  const { run } = state
  return (
    <div className="bbw-output-panel">
      <span className="bss-help">
        Run {run.id} · <span className={`bbw-run bbw-run-${jobRunTone(run.status)}`}>{run.status}</span> · started {absoluteTimeText(run.started_at)}
        {run.finished_at ? ` · finished ${absoluteTimeText(run.finished_at)}` : ''}
      </span>
      <pre className="bbw-output">{runOutputText(run)}</pre>
    </div>
  )
}
