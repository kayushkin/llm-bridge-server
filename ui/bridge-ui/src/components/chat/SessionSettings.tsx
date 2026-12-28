import { useState } from 'react'
import {
  useActiveSession,
  usePendingSession,
  useSessionActions,
  useHarness,
  useHarnessCapabilities,
  useModels,
  useManagedSession,
  useSessionInfo,
  type useSessionControls,
  isHarnessSubagent,
} from '@kayushkin/chat-core'
import type { NewSessionTarget } from './useNewSessionTarget'
import { shownSettingValue, type PendingSettingPick } from './sessionSettingPick'
import { chipModelSetting, effortBarsFilled } from '../../sessionHeader'
import { PERSISTENT_MODE_EXPLANATION, effortLabel, effortLevelsFor, persistentModeSwitch, speedExplanation, speedPicker } from '../../harnessModels'
import { LineIcon } from './LineIcon'
import styles from './Chat.module.css'
import { SessionHandoffPanel } from './SessionHandoff'

/** The session controls, as the parent resolved them. See the note on `useSessionSettings`. */
type SessionControls = ReturnType<typeof useSessionControls>

/** The per-session settings, split by how often they are reached for.
 *
 *  This file used to be `ControlsBar.tsx` and drew a second bar between the thread and
 *  the composer. The bar is gone: its controls moved onto the top bar, which is where
 *  the rest of the session's state already lived, and the row it occupied went back to
 *  the transcript. The rename is not cosmetic — nothing here is a bar any more, and a
 *  file called `ControlsBar` that renders two disconnected clusters would be lying about
 *  what it does.
 *
 *  The split is by REACH, not by capability:
 *
 *  - `ModelChip` is what sits on the desktop top bar: the model picker, with the effort
 *    level drawn on it as bars. Compact sits beside the context ring there, in
 *    `SessionUsage`, and a refused setting is stated by `SessionControlError`.
 *  - `SessionSettingsInline` is the same three as plain controls, for the phone's
 *    chrome sheet, where the header is not drawn.
 *  - `SessionSettingsPanel` is what sits inside the header's details dropdown: effort,
 *    speed, persistent mode, Fork and the handoff picker. Each is used once in a while,
 *    so it costs one click.
 *
 *  Everything is still gated on the harness's own capability set (`GET /harnesses`),
 *  never a per-harness list written here — a harness that does not advertise `model`
 *  simply gets no model picker.
 */

/** Everything both clusters need, resolved once.
 *
 *  ⚠️ `controls` arrives as a PROP and is not re-resolved here. `useSessionControls`'s
 *  `compacting` is hook-local `useState`, set by whichever instance called `compact()`.
 *  The Turns pane shows a "Compacting context…" strip off the same flag, so a second
 *  call of the hook in either place would give one of them a flag that can never go
 *  true. `Chat` owns the single instance and hands it to every consumer.
 *
 *  The gate is SPLIT, not one flag. Model, effort, speed and persistent mode are PRE-START
 *  settings: they are what a chat is worth choosing before it exists, and a user who has
 *  to send a message first has already spent a turn on the wrong model. So they resolve for a
 *  pending pane as well as a live session. Compact and Fork do not — neither means
 *  anything before there is a session to compact or fork.
 *
 *  The two halves also write to different places. On a live session a pick is a
 *  `POST /sessions/{id}/config`. On a pending pane there is no session id to post to, so
 *  the pick is recorded on the pending pane itself (`patchPending`) and chat-core applies
 *  it in the single config call it already makes right after the lazy create. */
export function useSessionSettings(newTarget: NewSessionTarget, controls: SessionControls) {
  const { id, summary } = useActiveSession()
  const pending = usePendingSession()
  const { patchPending } = useSessionActions()

  // A pending pane names the harness its first message will create the session on, which
  // is what lets the capability gate and the model list resolve before the session exists.
  const isPending = !id && !!pending
  const harness = summary?.harness ?? pending?.harness ?? null
  const capabilities = useHarnessCapabilities(harness)
  // ⚠️ `pty` is NOT in `capabilities`. It is a top-level boolean on the harness registry
  // row — `GET /harnesses` reports claude_code with `pty: true` and capabilities
  // `['compact','fork','model','effort','tools','system_prompt']` — so `capabilities.has('pty')`
  // is false for every harness that supports it, and a control gated that way would
  // never appear at all. See chat-core's `useHarness`.
  const harnessRow = useHarness(harness)
  const models = useModels(harness)
  const { setConfig } = controls
  const { session: managed } = useManagedSession(id)
  const { info } = useSessionInfo(id)

  // Model, effort, speed & persistent mode are LIVE changes on an existing session (POST /config via setConfig).
  // The selects show the session's saved harnessConfig. A pick is held only while its
  // request is out, and only on the session it was made on (`shownSettingValue`); when the
  // server answers, chat-core has put what it saved into that harnessConfig, so dropping
  // the pick shows the accepted value, or the saved one after a refusal. setConfig is LOUD
  // (it rethrows on any non-2xx); the rejection is swallowed here only so a refused change
  // does not become an unhandled rejection — it still surfaces through `controls.error`.
  const configuredModel = managed?.harnessConfig?.model ?? ''
  const configuredEffort = managed?.harnessConfig?.effort ?? ''
  const configuredPersistent = managed?.harnessConfig?.persistent === true
  const configuredServiceTier = managed?.harnessConfig?.serviceTier ?? ''
  const [modelPick, setModelPick] = useState<PendingSettingPick<string> | null>(null)
  const [effortPick, setEffortPick] = useState<PendingSettingPick<string> | null>(null)
  const [persistentPick, setPersistentPick] = useState<PendingSettingPick<boolean> | null>(null)
  const [serviceTierPick, setServiceTierPick] = useState<PendingSettingPick<string> | null>(null)
  const model = shownSettingValue(modelPick, id, configuredModel)
  const effort = shownSettingValue(effortPick, id, configuredEffort)

  // A subagent that runs inside its parent's process has settings of its own on record and
  // nothing that reads them, so none is offered.
  const acceptsChanges = !!id && !!summary && !isHarnessSubagent(summary)

  // On a pending pane the store IS the value: `patchPending` is synchronous, so there is
  // nothing to reconcile against and no local copy that could disagree with it.
  const modelValue = isPending ? pending?.model ?? '' : model
  const effortValue = isPending ? pending?.effort ?? '' : effort
  const persistent = isPending
    ? pending?.persistent === true
    : shownSettingValue(persistentPick, id, configuredPersistent)
  const serviceTier = isPending ? pending?.serviceTier ?? '' : shownSettingValue(serviceTierPick, id, configuredServiceTier)
  // The level the harness says it runs at (SessionInfo.effort). With nothing chosen it
  // names the default the harness picked — Claude Code's differs by model. A pending
  // pane has no harness yet to ask, so it has none.
  const reportedEffort = isPending ? '' : info?.effort ?? ''
  const runningModel = info?.model ?? ''
  // What the model takes, as the harness's own program says. With no model chosen it is
  // the one the harness runs; before that is known, a new chat's is the harness's choice.
  const listedModels = harnessRow?.modelList?.models
  const settingsModel = modelValue || (isPending ? '' : matchRunningModel(models, runningModel).value)
  const effortLevels = effortLevelsFor(listedModels, settingsModel)
  // A terminal session runs the harness's own screen, which neither setting reaches.
  const persistentSwitch = summary?.mode === 'pty' ? null : persistentModeSwitch(listedModels, settingsModel)
  const speeds = summary?.mode === 'pty' ? null : speedPicker(listedModels, settingsModel)

  // A deliberate pick is also the user telling us what they want next time, so it is
  // written back as the harness's saved default — MERGED over the record already stored,
  // never in place of it (see `rememberDefaults`; a bare write deletes that harness's
  // spend ceiling and disabled-tool list).
  //
  // The live path remembers only AFTER the server accepts. A refused model is not a
  // preference, and saving it would make every subsequent new chat start on a model this
  // instance has already said it cannot run. A pending pane has nothing to refuse it yet,
  // so its pick is recorded immediately.
  const remember = (override: { model?: string; effort?: string }) => {
    if (harness) newTarget.rememberDefaults(harness, override)
  }

  const chooseModel = (next: string) => {
    if (isPending) {
      const keepsPersistent = persistentModeSwitch(listedModels, next)?.unavailableBecause === null
      const keepsSpeed = speedPicker(listedModels, next)?.tiers.some((tier) => tier.id === serviceTier)
      patchPending({
        model: next,
        ...(persistent && !keepsPersistent ? { persistent: false } : {}),
        ...(serviceTier && !keepsSpeed ? { serviceTier: '' } : {}),
      })
      remember({ model: next })
      return
    }
    if (!id) return
    const pick = { sessionId: id, value: next }
    setModelPick(pick)
    void setConfig({ model: next })
      .then(() => remember({ model: next }))
      .catch(() => {})
      // Only this pick is dropped: a later one made while this request was out stays.
      .finally(() => setModelPick((current) => (current === pick ? null : current)))
  }
  const chooseEffort = (next: string) => {
    if (isPending) {
      patchPending({ effort: next })
      remember({ effort: next })
      return
    }
    if (!id) return
    const pick = { sessionId: id, value: next }
    setEffortPick(pick)
    void setConfig({ effort: next })
      .then(() => remember({ effort: next }))
      .catch(() => {})
      .finally(() => setEffortPick((current) => (current === pick ? null : current)))
  }
  // Never remembered as a default: a chat that works on by itself for hours is a choice
  // made for that chat.
  const choosePersistent = (next: boolean) => {
    if (isPending) {
      patchPending({ persistent: next })
      return
    }
    if (!id) return
    const pick = { sessionId: id, value: next }
    setPersistentPick(pick)
    void setConfig({ persistent: next })
      .catch(() => {})
      .finally(() => setPersistentPick((current) => (current === pick ? null : current)))
  }
  // Nor is a speed: a faster one costs more, so each chat asks for its own.
  const chooseServiceTier = (next: string) => {
    if (isPending) {
      patchPending({ serviceTier: next })
      return
    }
    if (!id) return
    const pick = { sessionId: id, value: next }
    setServiceTierPick(pick)
    void setConfig({ serviceTier: next })
      .catch(() => {})
      .finally(() => setServiceTierPick((current) => (current === pick ? null : current)))
  }

  return {
    forkedFromSessionId: managed?.sessionId === id ? managed?.forkedFromSessionId : undefined,
    capabilities,
    models,
    modelValue,
    effortValue,
    reportedEffort,
    /** The levels the session's model takes, lowest first; empty for one with none. */
    effortLevels,
    persistent,
    /** Null where the harness has no persistent mode. */
    persistentSwitch,
    /** The id of the speed chosen, empty at standard. */
    serviceTier,
    /** Null where the harness has only standard speed. */
    speeds,
    chooseModel,
    chooseEffort,
    choosePersistent,
    chooseServiceTier,
    isPending,
    acceptsChanges,
    /** Whether the harness's record and its models have come, which decide what the model
     *  chip shows and so how wide it is. */
    modelChoicesKnown: harnessRow !== null && (!capabilities.has('model') || models.length > 0),
    /** What the harness reports it is actually RUNNING, which is not the same question as
     *  what override is set. See the note in `ModelPicker`. */
    runningModel,
    /** Whether this harness can be switched between events and pty at all. */
    supportsPty: harnessRow?.pty === true,
    /** Which I/O mode the session is in now: `events`, `pty`, or empty before the
     *  summary lands. */
    sessionMode: summary?.mode ?? '',
    /** True when either half of the gate is open, so a caller can skip rendering a
     *  container that would otherwise be empty. */
    anySettings: acceptsChanges || isPending,
  }
}

type Settings = ReturnType<typeof useSessionSettings>

/** The model picker.
 *
 *  The select's VALUE is the override on `harness_config`, and an empty value honestly
 *  means "no override; the harness picks". That leaves a picker whose whole job is model
 *  selection unable to say what the session is actually running. The harness reports that
 *  separately as `info.model`, so it is named on the EMPTY OPTION's label rather than
 *  seeded as the value: seeding it would make an un-overridden session look identical to
 *  one deliberately pinned to that model, and re-picking the shown value would convert a
 *  default into an override without the user asking for one.
 *
 *  ## Short names
 *
 *  Each option shows model-store's `short_name` — `opus-4.6` rather than
 *  `Claude Opus 4.6` — because this now sits on a top bar beside eight other controls and
 *  a 180px select was the widest thing on it. The full `label` moves to the option's own
 *  `title`, so the shortening costs a hover rather than the information.
 *
 *  When a model has no `short_name` yet the option falls back to the model ID, and that is
 *  deliberately NOT a fallback to `label`: the ID is the model's canonical identity rather
 *  than a guess at a nickname, and showing it makes a missing nickname visible so it gets
 *  filled in. Falling back to the full name would hide the gap forever. */
/** A trailing bracketed variant on a running-model string, e.g. the `[1m]` in
 *  `claude-opus-5[1m]`. */
const MODEL_VARIANT_SUFFIX = /\[[^\]]+\]$/

/** Resolve what the harness says it is RUNNING against the model registry, as a short
 *  form for the closed select and a full form for its tooltip.
 *
 *  A plain `find` on the id is not enough, and the gap is visible rather than theoretical:
 *  Claude Code reports `claude-opus-5[1m]` for the million-token context variant, and the
 *  registry has no row under that id — only `claude-opus-5`. The exact lookup missed, and
 *  the placeholder fell all the way through to the raw string, which is the long name in a
 *  132px select that the short names existed to get rid of.
 *
 *  So: match exactly, and failing that match again with the variant stripped — then put
 *  the variant BACK on the short name (`opus-5[1m]`). Dropping it is not an option. It is
 *  the harness distinguishing a 1M-context model from a 200k one, which is the single most
 *  useful thing about that string, and a picker that quietly reported the wrong context
 *  window would be worse than one that reported an ugly id.
 *
 *  When neither lookup matches, the raw string survives untouched. That is the registry
 *  honestly having nothing to say about this model, not a license to invent a nickname. */
function matchRunningModel(
  models: { value: string; label: string; shortName: string }[],
  runningModel: string,
): { value: string; short: string; full: string } {
  if (!runningModel) return { value: '', short: '', full: '' }

  const exact = models.find((m) => m.value === runningModel)
  if (exact) return { value: exact.value, short: exact.shortName || exact.value, full: exact.label }

  const variant = runningModel.match(MODEL_VARIANT_SUFFIX)?.[0] ?? ''
  if (variant) {
    const base = runningModel.slice(0, -variant.length)
    const baseMatch = models.find((m) => m.value === base)
    if (baseMatch) {
      return {
        value: baseMatch.value,
        short: `${baseMatch.shortName || baseMatch.value}${variant}`,
        full: `${baseMatch.label} ${variant}`,
      }
    }
  }

  return { value: runningModel, short: runningModel, full: runningModel }
}

function ModelPicker({ settings }: { settings: Settings }) {
  const { models, modelValue, chooseModel, runningModel } = settings

  const running = matchRunningModel(models, runningModel)
  // The placeholder falls back to the model ID, NEVER to `label`. `label` carries the
  // per-million cost suffix (`Claude Opus 5 ($15/$75)`), which is a fine thing to read in
  // a dropdown row and a terrible thing to squeeze into a 132px closed select — a
  // `<select>` cannot ellipsis, so it clipped mid-character to `auto (Claude Opus 5 ($15/$7`.
  // The ID is short, canonical, and matches what the options themselves fall back to.
  const runningShort = running.short
  const placeholder = runningShort ? `auto (${runningShort})` : 'Model'
  const title = runningShort
    ? `Model — running ${running.full}${modelValue ? '' : ' (harness default, no override set)'}`
    : 'Model'

  return (
    <select
      className={`bc-ctrl-select ${styles.modelPicker}`}
      value={modelValue}
      onChange={(e) => chooseModel(e.target.value)}
      aria-label="Model"
      title={title}
    >
      <option value="" title={title}>{placeholder}</option>
      <ModelOptions models={models} modelValue={modelValue} />
    </select>
  )
}

/** The models to pick from. The one in force is listed even when the harness no longer
 *  offers it: a select with no option for its value shows nothing. */
function ModelOptions({ models, modelValue }: Pick<Settings, 'models' | 'modelValue'>) {
  return (
    <>
      {modelValue && !models.some((m) => m.value === modelValue) && (
        <option value={modelValue} title="No longer offered by the harness">{modelValue}</option>
      )}
      {models.map((m) => (
        <option key={m.value} value={m.value} title={m.label}>
          {m.shortName || m.value}
        </option>
      ))}
    </>
  )
}

/** The model picker, Compact, and — only when something has just been refused — the
 *  error chip, as plain controls. The phone's chrome sheet draws these (`BridgeChat`);
 *  the desktop header draws `ModelChip`, `SessionUsage`'s Compact and
 *  `SessionControlError` instead.
 *
 *  A refused setting is stated beside the control, not behind a menu: without it the
 *  select silently snaps back to its old value and the user is told nothing. */
export function SessionSettingsInline({
  settings,
  controls,
}: {
  settings: Settings
  controls: SessionControls
}) {
  const { capabilities, models, acceptsChanges, anySettings } = settings
  const { compact, compacting } = controls

  if (!anySettings) return null

  return (
    <>
      {capabilities.has('model') && models.length > 0 && <ModelPicker settings={settings} />}

      {/* Compact stays behind the LIVE half of the gate. There is nothing to compact
          before a session exists. */}
      {acceptsChanges && capabilities.has('compact') && (
        <button
          className={styles.iconButton}
          onClick={() => void compact().catch(() => {})}
          disabled={compacting}
          aria-label={compacting ? 'Compacting context' : 'Compact context'}
          title={compacting ? 'Compacting context…' : 'Compact context'}
        >
          {compacting ? '⏳' : '🗜'}
        </button>
      )}

      {/* A refused control is STATED, and stated visibly. Without it the select silently
          snaps back to its old value and the user is told nothing.

          The message stays as visible text rather than collapsing to a bare `⚠` with the
          sentence on a tooltip. Hover is not a channel on a touch screen and is not a
          channel anyone consults unprompted, so a hover-only refusal is a silent one with
          extra steps. It is width-capped and ellipsised instead: the row is `nowrap`, so an
          unbounded sentence here would shove the rest of the cluster off the edge, but a
          bounded one reads as "something was refused, and roughly what" — and the full text
          is still on `title` and `aria-label` for the rest. */}
      <SessionControlError error={controls.error} />
    </>
  )
}

/** A setting or an action (archive, rename) the server refused, stated on the row.
 *  Draws nothing while there is none. */
export function SessionControlError({ error }: { error: string | null }) {
  if (!error) return null
  return (
    <span
      className={`bc-status-chip bc-status-chip-error ${styles.settingsError}`}
      role="status"
      title={error}
      aria-label={`Control error: ${error}`}
    >
      <span className="bc-status-chip-label">⚠ {error}</span>
    </span>
  )
}

/** The model and the effort level as one chip on the desktop top bar: an icon, the
 *  model's short name, one bar per effort level its model takes, filled up to the level
 *  in force, a » at a speed above standard, and an ∞ while persistent mode is on.
 *
 *  The whole chip is the model picker. A native `<select>` lies over it, invisible, so
 *  a click anywhere on the chip opens the browser's own list and the control keeps the
 *  name "Model" for a keyboard and a screen reader. The chip shows what the harness
 *  reports it runs, model and effort, and the pick only where the harness reports
 *  nothing (`chipModelSetting`): a pick the harness refused must not look like what
 *  the session is doing. When the two disagree the chip carries a ≠ and the title
 *  names both. See `ModelPicker` for why the short name is never the model's full
 *  label.
 *
 *  The bars, the » and the ∞ only show their settings, all changed in the ⋯ menu. No
 *  bars are drawn for a level that is not known (`effortBarsFilled`). A harness with
 *  neither a model list nor a known effort level gets no chip. */
export function ModelChip({ settings }: { settings: Settings }) {
  const { capabilities, models, modelValue, chooseModel, runningModel, effortValue, reportedEffort, effortLevels, persistent, serviceTier, speeds, anySettings } = settings
  if (!anySettings) return null

  const canPickModel = capabilities.has('model') && models.length > 0
  const running = matchRunningModel(models, runningModel)
  const picked = models.find((m) => m.value === modelValue)
  const shown = chipModelSetting({
    pickedModel: modelValue,
    pickedShortName: modelValue ? picked?.shortName || modelValue : '',
    runningModelValue: running.value,
    runningShortName: running.short,
    pickedEffort: capabilities.has('effort') ? effortValue : '',
    reportedEffort: capabilities.has('effort') ? reportedEffort : '',
  })
  const effort = shown.effort
  const barsFilled = effortBarsFilled(effort, effortLevels)
  if (!canPickModel && barsFilled === null && !persistent && !serviceTier) return null
  const speed = speeds?.tiers.find((tier) => tier.id === serviceTier)
  const speedName = speed?.name ?? serviceTier

  const name = shown.name
  const placeholder = running.short ? `auto (${running.short})` : 'Model'
  const pickedName = picked?.label ?? modelValue
  const modelTitle = running.short
    ? `Model — running ${running.full}${modelValue ? '' : ' (harness default, no override set)'}${shown.modelDiffers ? `\nPicked ${pickedName}, which the harness refused or has not applied` : ''}`
    : modelValue
      ? `Model — ${pickedName}`
      : 'Model'
  const effortTitle = `\nEffort: ${effortLabel(effort)}${effortValue ? '' : ' (harness default)'}${shown.effortDiffers ? ` — picked ${effortLabel(effortValue)}, which the harness refused or has not applied` : ''}`
  const speedTitle = serviceTier ? `\nSpeed: ${speedName}.${speed ? ` ${speedExplanation(speed)}` : ''}` : ''
  const title = `${modelTitle}${barsFilled === null ? '' : effortTitle}${speedTitle}${persistent ? `\nPersistent mode is on. ${PERSISTENT_MODE_EXPLANATION}` : ''}`
  const differs = shown.modelDiffers || shown.effortDiffers

  return (
    <span className={`bc-header-model ${styles.modelChip}`} title={title}>
      <LineIcon name="model" small />
      {canPickModel && <span className={styles.modelChipName}>{name || 'Model'}</span>}
      {differs && <span className={styles.modelChipDiffers} aria-label="Differs from the picked setting">≠</span>}
      {barsFilled !== null && (
        <span className={`bc-header-effort ${styles.effortBars}`} role="img" aria-label={`Effort ${effortLabel(effort)}`}>
          {effortLevels.map((level, index) => (
            // Each bar is taller than the last, the highest as tall as the chip's text.
            <i key={level.value} style={{ height: `${Math.round(((index + 2) / (effortLevels.length + 1)) * 100)}%` }} data-filled={index < barsFilled || undefined} />
          ))}
        </span>
      )}
      {serviceTier && <span className={`bc-header-speed ${styles.modelChipMark}`} role="img" aria-label={`Speed ${speedName}`}>»</span>}
      {persistent && <span className={`bc-header-persistent ${styles.modelChipMark}`} role="img" aria-label="Persistent mode is on">∞</span>}
      {canPickModel && (
        <select
          className={styles.modelChipSelect}
          value={modelValue}
          onChange={(e) => chooseModel(e.target.value)}
          aria-label="Model"
          title={title}
        >
          <option value="">{placeholder}</option>
          <ModelOptions models={models} modelValue={modelValue} />
        </select>
      )}
    </span>
  )
}

/** The overflow cluster, rendered inside the header's details dropdown: reasoning effort,
 *  speed, persistent mode and Fork.
 *
 *  All are set-once settings. Effort is picked when a chat starts and rarely touched
 *  again, and Fork is a thing done deliberately rather than in passing — none earns a
 *  permanent slot on a row that has to stay one line wide.
 *
 *  Effort, speed and persistent mode keep the pre-start half of the gate (they are
 *  pending-pane settings like model), Fork keeps the live half. */
export function SessionSettingsPanel({
  settings,
  controls,
}: {
  settings: Settings
  controls: SessionControls
}) {
  const {
    capabilities,
    effortValue,
    reportedEffort,
    effortLevels,
    chooseEffort,
    persistent,
    persistentSwitch,
    choosePersistent,
    serviceTier,
    speeds,
    chooseServiceTier,
    acceptsChanges,
    anySettings,
    isPending,
    supportsPty,
    sessionMode,
  } = settings
  const { fork, forking, switchMode } = controls
  const [switchingMode, setSwitchingMode] = useState(false)
  const [handoffOpen, setHandoffOpen] = useState(false)

  if (!anySettings) return null
  const showEffort = capabilities.has('effort') && effortLevels.length > 0
  const showFork = acceptsChanges && capabilities.has('fork')
  const showMode = acceptsChanges && supportsPty
  if (!showEffort && !speeds && !persistentSwitch && !showFork && !showMode && !acceptsChanges) return null

  const isPty = sessionMode === 'pty'
  const nextMode: 'events' | 'pty' = isPty ? 'events' : 'pty'
  const speed = speeds?.tiers.find((tier) => tier.id === serviceTier)

  return (
    <div className={styles.detailsSection}>
      <span className={styles.detailsSectionLabel}>Session settings</span>
      {showEffort && (
        <select
          className="bc-ctrl-select"
          value={effortValue}
          onChange={(e) => chooseEffort(e.target.value)}
          aria-label="Reasoning effort"
          title="Reasoning effort"
        >
          {/* The empty option names the level in force only while nothing is chosen;
              once a level is chosen it shows as itself, and a "Default (High)" beside a
              chosen High would read as a second setting. */}
          <option value="">
            {effortValue === '' && reportedEffort ? `Default (${effortLabel(reportedEffort)})` : 'Default'}
          </option>
          {/* A saved default the model does not take. The server lowers it at the start. */}
          {effortValue && !effortLevels.some((level) => level.value === effortValue) && (
            <option value={effortValue}>{effortLabel(effortValue)}, or the closest it takes</option>
          )}
          {effortLevels.map((level) => (
            <option key={level.value} value={level.value} title={level.description}>{effortLabel(level.value)}</option>
          ))}
        </select>
      )}
      {speeds && (
        <span className={styles.speedPicker} title={speeds.unavailableBecause ?? 'Speed'}>
          <select
            className="bc-ctrl-select"
            value={serviceTier}
            onChange={(e) => chooseServiceTier(e.target.value)}
            disabled={speeds.unavailableBecause !== null && !serviceTier}
            aria-label="Speed"
          >
            <option value="">Standard speed</option>
            {speeds.tiers.map((tier) => (
              <option key={tier.id} value={tier.id} title={speedExplanation(tier)}>{tier.name}{tier.outsidePlan ? ' (paid from credits)' : ''}</option>
            ))}
            {/* A speed the model lacks: the server puts it back to standard at the next change. */}
            {serviceTier && !speed && <option value={serviceTier}>{serviceTier}</option>}
          </select>
          {speeds.unavailableBecause && <span className={styles.settingNote}>{speeds.unavailableBecause}</span>}
        </span>
      )}
      {persistentSwitch && (
        <label
          className={`bc-ctrl-btn ${styles.persistentSwitch}`}
          title={persistentSwitch.unavailableBecause ?? PERSISTENT_MODE_EXPLANATION}
        >
          <input
            type="checkbox"
            role="switch"
            checked={persistent}
            // It can always be turned off, whatever the model.
            disabled={persistentSwitch.unavailableBecause !== null && !persistent}
            onChange={(e) => choosePersistent(e.target.checked)}
          />
          Persistent
          {persistentSwitch.unavailableBecause && <span className={styles.settingNote}>{persistentSwitch.unavailableBecause}</span>}
        </label>
      )}
      {showFork && (
        <button
          className="bc-ctrl-btn"
          onClick={() => void fork().catch(() => {})}
          disabled={forking}
          title="Fork session"
        >
          {forking ? 'Forking…' : 'Fork'}
        </button>
      )}
      {/* The header's sticker opens the same picker. It is here too because a phone draws
          no header, only this panel. */}
      {acceptsChanges && (
        <button className="bc-ctrl-btn" onClick={() => setHandoffOpen(shown => !shown)} aria-expanded={handoffOpen}>
          Hand off…
        </button>
      )}
      {/* The events ↔ pty switch, and the only way to reach a terminal from chat.
          Behind the `⋯` panel rather than on the header row: 23 of 9,629 sessions on this
          host are pty, so it is a control almost nobody wants on screen, and the row it
          would sit on already carries nine.

          It is NOT gated on the turn being idle, and bridge-ui's is. The server kills and
          respawns the harness with --resume, so switching mid-generation loses the partial
          response — but the client cannot tell a running turn from a stale `model_generating`
          it has not settled yet, and disabling the button on that reading is what leaves a
          user unable to act on a session that is already stuck. The server enforces the
          real rule; a refusal comes back on `controls.error` rather than being predicted
          here. */}
      {showMode && (
        <button
          className="bc-ctrl-btn"
          onClick={() => {
            setSwitchingMode(true)
            void switchMode(nextMode)
              .catch(() => {})
              .finally(() => setSwitchingMode(false))
          }}
          disabled={switchingMode}
          aria-label={`Switch to ${nextMode} mode`}
          title={
            isPty
              ? 'Switch back to events mode — the terminal closes'
              : 'Switch to pty mode — restarts the harness with --resume and opens a terminal'
          }
        >
          {switchingMode ? 'Switching…' : `Mode: ${isPty ? 'pty' : 'events'}`}
        </button>
      )}
      {speed && (
        <p className={styles.detailsSectionNote}>
          {speed.name}: {speedExplanation(speed)}{isPending ? '' : ' A change applies from your next message.'}
        </p>
      )}
      {persistentSwitch && persistent && (
        <p className={styles.detailsSectionNote}>
          {PERSISTENT_MODE_EXPLANATION}{isPending ? '' : ' A change applies from your next message; a turn already running keeps its mode until it ends or you stop it.'}
        </p>
      )}
      {acceptsChanges && handoffOpen && <SessionHandoffPanel controls={controls} onDone={() => setHandoffOpen(false)} />}
    </div>
  )
}

/** The context readout: a small ring in the header row that fills as the context window
 *  does, with the percentage printed inside it. The exact token pair is in its title. It sits
 *  next to the cost chip, so the two numbers about what a session has used read as one
 *  group, and it takes no row of its own; it replaced a strip along the header's bottom
 *  edge that did.
 *
 *  ⚠️ Renders NOTHING without a real measurement. "0%" is a different answer from "no
 *  reading yet", not a smaller one — a session that has reported no usage has no context
 *  measurement at all, and painting an empty ring with `0%` beside it would claim it did.
 *
 *  The arc is clamped to a full circle while the readout is not: a session over its limit
 *  should say `120%`, which is the fact, but an arc past 360° just draws over itself.
 *  `data-fill` carries the clamped figure so the clamp can be asserted without doing
 *  geometry on the SVG. */
export function ContextRing({
  tokens,
  limit,
  pct,
  autoCompactPercent,
}: {
  tokens: number
  limit: number
  pct: number
  /** Where around the ring the harness compacts by itself, 0 to 100. Only from a
   *  threshold the session reported (`autoCompactNotch`); absent, no notch is drawn. */
  autoCompactPercent?: number
}) {
  if (!(tokens > 0 && limit > 0)) return null

  const tone = pct >= 90 ? 'Crit' : pct >= 70 ? 'Warn' : ''
  const pctLabel = pct.toFixed(0)
  const fill = Math.min(100, pct)
  // A circle of radius 10 in a 24×24 box; the arc is a dash of `fill`% of its length.
  const circumference = 2 * Math.PI * 10

  return (
    <span
      className={`${styles.contextRing}${tone ? ` ${styles[`contextRing${tone}`]}` : ''}`}
      title={`Context window: ${tokens.toLocaleString()} / ${limit.toLocaleString()} tokens (${pctLabel}%)${autoCompactPercent !== undefined ? `; compacts by itself at ${autoCompactPercent.toFixed(0)}%` : ''}`}
    >
      <svg viewBox="0 0 24 24" className={styles.contextRingSvg} aria-hidden>
        <circle cx="12" cy="12" r="10" className={styles.contextRingTrack} />
        <circle
          cx="12"
          cy="12"
          r="10"
          className={styles.contextRingArc}
          data-fill={fill}
          strokeDasharray={`${(fill / 100) * circumference} ${circumference}`}
          transform="rotate(-90 12 12)"
        />
        {autoCompactPercent !== undefined && (
          // A short tick across the ring's stroke, turned to the threshold's place.
          <line
            x1="12"
            y1="0"
            x2="12"
            y2="4.6"
            className={styles.contextRingNotch}
            data-auto-compact-percent={autoCompactPercent}
            transform={`rotate(${(autoCompactPercent / 100) * 360} 12 12)`}
          />
        )}
        <text x="12" y="12" className={styles.contextRingNumber}>{pctLabel}</text>
      </svg>
      <span
        className={styles.contextRingReadout}
        role="status"
        aria-label={`Context window ${pctLabel}% full, ${tokens.toLocaleString()} of ${limit.toLocaleString()} tokens`}
      >
        {pctLabel}%
      </span>
    </span>
  )
}
