import { useEffect, useMemo, useRef, useState } from 'react'
import { isHarnessSubagent, useActiveSession, useHarness, useManagedSession, useModels, useSessionStatus, type useSessionControls } from '@kayushkin/chat-core'
import type { SessionHandoffOption, SessionHandoffOptions } from '@kayushkin/llm-bridge-types'
import { harnessSubscriptionUse } from '../../subscriptionLimits'
import { tooltip } from '../../tooltip'
import {
  endsPersistentMode,
  handoffButtonText,
  handoffConsequence,
  handoffMachines,
  handoffOptionDetail,
  handoffRequest,
  handoffSuggestions,
  optionOnPickedMachine,
  optionTakesChat,
  optionsInHarnessOrder,
  runsOnLabel,
  turnRefusedForUsageLimit,
  usageLimitText,
  useSessionHandoffOptions,
  type HandoffMachine,
} from '../../sessionHandoff'
import { useBridgeHarnesses } from '../../useBridgeHarnesses'
import { useBridgeMachines } from '../../useBridgeMachines'
import { useRunsOnNames } from '../../useRunsOnNames'
import { useMarkSubscriptionLimitsWatched, useSubscriptionLimits } from '../../useSubscriptionLimits'
import {
  HARNESS_PANE,
  HarnessLogo,
  MACHINE_PANE,
  MachinePicture,
  SubscriptionUseTail,
  dimmed,
  moveFocusBetweenRunTargetRows,
  useKindOfMachine,
  withSubscriptionUse,
} from './RunTargetRows'

type SessionControls = ReturnType<typeof useSessionControls>

const NOT_SUPPORTED_TEXT = 'This server cannot hand a chat off yet.'

/** The picker: which machine, harness and model carries this chat on. The header's
 *  harness sticker opens it, the session settings hold it (the phone's way in), and the
 *  usage-limit card draws it for every choice beyond its own. `onDone` is called when
 *  the chat was handed off and nothing is left to say; a message that was then not sent
 *  again goes to `onResendError`, and is stated here when there is none. */
export function SessionHandoffPanel({ controls, takesFocus = false, onDone, onResendError }: {
  controls: SessionControls
  /** It opened in a pop-up of its own, so the arrow keys belong to it. */
  takesFocus?: boolean
  onDone?: () => void
  onResendError?: (message: string) => void
}) {
  const { id, summary } = useActiveSession()
  const [notSentAgain, setNotSentAgain] = useState<string | null>(null)
  const handedOff = (resendError: string | null) => {
    if (!resendError) onDone?.()
    else if (onResendError) onResendError(resendError)
    else setNotSentAgain(resendError)
  }
  const lookup = useSessionHandoffOptions(id, true, summary?.instanceId, summary?.state)
  return (
    <div className="bc-handoff" data-lookup={lookup.state}>
      <div className="bc-handoff-title">Hand off this chat</div>
      {lookup.state === 'loading' && <div className="bc-handoff-note bc-delayed-loading-message">Reading where it can go…</div>}
      {lookup.state === 'not_supported' && <div className="bc-handoff-note">{NOT_SUPPORTED_TEXT}</div>}
      {lookup.state === 'failed' && <div className="bc-handoff-error" role="alert">Could not read where it can go: {lookup.error}</div>}
      {lookup.state === 'found' && (
        // Keyed by what the chat runs on: after a handoff the picker starts over from there.
        <HandoffPicker key={`${id} ${lookup.options.current.instance_id} ${lookup.options.current.model}`} answer={lookup.options} controls={controls} takesFocus={takesFocus} onHandedOff={handedOff} />
      )}
      {notSentAgain && <div className="bc-handoff-error" role="alert">{notSentAgainText(notSentAgain)}</div>}
    </div>
  )
}

function notSentAgainText(resendError: string): string {
  return `The chat was handed off, but your last message was not sent again: ${resendError}`
}

/** The two panes of the New session menu, on this chat: the machines, then what the chat
 *  can run on at the picked one. The picker opens on what the chat runs on now. A press
 *  picks and starts nothing, because the model is chosen here too: the button under the
 *  panes says what will happen, and does it. */
function HandoffPicker({ answer, controls, takesFocus, onHandedOff }: {
  answer: SessionHandoffOptions
  controls: SessionControls
  takesFocus: boolean
  onHandedOff: (resendError: string | null) => void
}) {
  const names = useRunsOnNames()
  const panesRef = useRef<HTMLDivElement>(null)
  const machines = useMemo(() => handoffMachines(answer), [answer])
  const [pickedMachineId, setPickedMachineId] = useState(answer.current.machine_id ?? '')
  const [pickedInstanceId, setPickedInstanceId] = useState<string | null>(answer.current.instance_id ?? null)
  const [pickedModel, setPickedModel] = useState<string | null>(null)
  const [resend, setResend] = useState(answer.has_unanswered_message === true)
  const [failure, setFailure] = useState<string | null>(null)
  // The harness rows show how much of each subscription is used; ask
  // usage-store for a fresh reading while they are on screen.
  useMarkSubscriptionLimitsWatched()

  // Focus the panes when the picker opens in a pop-up, so the arrow keys reach them.
  useEffect(() => {
    if (takesFocus) panesRef.current?.focus()
  }, [takesFocus])

  const pickedMachine = machines.find(machine => machine.machineId === pickedMachineId)
  const picked = pickedMachine?.options.find(option => option.runs_on.instance_id === pickedInstanceId && optionTakesChat(option)) ?? null
  const models = useModels(picked?.runs_on.harness ?? null)
  const listedModels = useHarness(picked?.runs_on.harness ?? null)?.modelList?.models
  const isPersistent = useManagedSession(answer.session_id).session?.harnessConfig?.persistent === true

  // The model the chat runs on now, or the one the server would give it over there,
  // until another is picked.
  const model = pickedModel ?? (picked?.is_current_instance ? answer.current.model : picked?.runs_on.model) ?? ''
  const request = picked && handoffRequest(answer.current, picked, model, resend)
  const busy = controls.handingOff
  const pick = (option: SessionHandoffOption | null) => {
    // Another harness has other models; the same one on another machine has these.
    if (option?.runs_on.harness !== picked?.runs_on.harness) setPickedModel(null)
    setPickedInstanceId(option?.runs_on.instance_id ?? null)
    setFailure(null)
  }
  const pickMachine = (machine: HandoffMachine) => {
    setPickedMachineId(machine.machineId)
    pick(optionOnPickedMachine(machine, picked?.runs_on.harness ?? answer.current.harness))
  }
  const submit = () => {
    if (!request) return
    setFailure(null)
    controls.handOff(request).then(
      ({ resendError }) => onHandedOff(resendError),
      error => setFailure(error instanceof Error ? error.message : String(error)),
    )
  }

  return (
    <>
      {answer.refused_because && <div className="bc-handoff-note" role="status">Not now: {answer.refused_because}.</div>}
      <div className="bc-run-target-panes" ref={panesRef} tabIndex={-1} onKeyDown={event => moveFocusBetweenRunTargetRows(event, panesRef.current)}>
        <div className="bc-run-target-pane" data-pane={MACHINE_PANE} role="radiogroup" aria-label="Machine">
          <div className="bc-run-target-section" aria-hidden>Machine</div>
          <HandoffMachineRows machines={machines} pickedMachineId={pickedMachineId} onPick={pickMachine} />
        </div>
        <div className="bc-run-target-pane" data-pane={HARNESS_PANE} role="radiogroup" aria-label="Harness">
          <div className="bc-run-target-section" aria-hidden>Harness</div>
          {pickedMachine
            ? <HandoffHarnessRows machine={pickedMachine} pickedInstanceId={picked?.runs_on.instance_id ?? null} onPick={pick} />
            : <div className="bc-run-target-note">Pick a machine.</div>}
        </div>
      </div>
      <div className="bc-handoff-foot">
        {picked && (models.length > 0 || model) && (
          <label className="bc-handoff-model">
            <span>Model</span>
            <select className="bc-ctrl-select" value={model} disabled={busy} onChange={event => setPickedModel(event.target.value)} aria-label="Model to hand off to">
              {!model && <option value="">The harness's own default</option>}
              {model && !models.some(listed => listed.value === model) && <option value={model}>{names.modelName(model)}</option>}
              {models.map(listed => (
                <option key={listed.value} value={listed.value} title={listed.label}>{listed.shortName || listed.value}</option>
              ))}
            </select>
          </label>
        )}
        {answer.has_unanswered_message && <ResendChoice checked={resend} onChange={setResend} disabled={busy} />}
        {picked && request && <p className="bc-handoff-consequence">{handoffConsequence(answer.current, picked, isPersistent && endsPersistentMode(answer.current, picked, model, listedModels))}</p>}
        <button type="button" className="bc-handoff-submit" onClick={submit} disabled={!request || busy || !!answer.refused_because}>
          {busy ? 'Handing off…'
            : !picked ? 'Pick a harness'
            : request ? handoffButtonText(answer.current, picked, model, names)
            : 'Pick another machine, harness or model'}
        </button>
        {failure && <div className="bc-handoff-error" role="alert">Not handed off: {failure}</div>}
      </div>
    </>
  )
}

/** A row per machine: its picture and name, with how loaded it is under the name, or why
 *  nothing there can take the chat. */
function HandoffMachineRows({ machines, pickedMachineId, onPick }: {
  machines: readonly HandoffMachine[]
  pickedMachineId: string
  onPick: (machine: HandoffMachine) => void
}) {
  const { machines: registered } = useBridgeMachines()
  const kindOfMachine = useKindOfMachine()
  return (
    <>
      {machines.map(machine => {
        const unavailable = machine.unavailableBecause !== null
        return (
          <button
            key={machine.machineId}
            type="button"
            role="radio"
            aria-checked={machine.machineId === pickedMachineId}
            className="bc-run-target-row"
            data-machine={machine.machineId}
            {...dimmed(unavailable)}
            {...tooltip(machine.busyBecause ? `Busy: ${machine.busyBecause}` : null)}
            onClick={() => { if (!unavailable) onPick(machine) }}
          >
            <MachinePicture
              kind={kindOfMachine.get(machine.machineId) ?? null}
              emoji={registered.find(candidate => candidate.id === machine.machineId)?.emoji || null}
            />
            <span className="bc-run-target-row-lines">
              <span className="bc-run-target-row-first-line">
                <span className="bc-run-target-row-name">{machine.name}</span>
                {machine.isCurrent && <span className="bc-run-target-row-tail">now</span>}
              </span>
              <span className="bc-run-target-row-detail">
                {machine.unavailableBecause ?? machine.load}
                {machine.busyBecause && !unavailable && <> · <span className="bc-handoff-busy">busy</span></>}
              </span>
            </span>
          </button>
        )
      })}
    </>
  )
}

/** What the chat could run on at one machine, in the New session menu's order: the
 *  harness's logo and name with how much of its subscription is used, and under the name
 *  what stands in its way or what the reader should know of it. */
function HandoffHarnessRows({ machine, pickedInstanceId, onPick }: {
  machine: HandoffMachine
  pickedInstanceId: string | null
  onPick: (option: SessionHandoffOption) => void
}) {
  const { harnesses, harnessMap, basePath } = useBridgeHarnesses()
  const { limits, error: limitsError } = useSubscriptionLimits()
  const nowSeconds = Date.now() / 1000
  const options = useMemo(() => optionsInHarnessOrder(machine.options, harnesses.map(info => info.name)), [machine.options, harnesses])
  return (
    <>
      {options.map(option => {
        const harness = option.runs_on.harness
        const info = harnessMap.get(harness)
        const label = info?.label || harness
        const use = harnessSubscriptionUse(info, limits, nowSeconds)
        const takesChat = optionTakesChat(option)
        const detail = handoffOptionDetail(option)
        return (
          <button
            key={option.runs_on.instance_id}
            type="button"
            role="radio"
            aria-checked={option.runs_on.instance_id === pickedInstanceId}
            className="bc-run-target-row"
            {...dimmed(!takesChat)}
            {...tooltip(withSubscriptionUse(`${label} on ${machine.name}`, use, nowSeconds))}
            onClick={() => { if (takesChat) onPick(option) }}
          >
            <HarnessLogo harness={harness} info={info} basePath={basePath} />
            <span className="bc-run-target-row-lines">
              <span className="bc-run-target-row-first-line">
                <span className="bc-run-target-row-name">{label}</span>
                <SubscriptionUseTail use={use} />
                {option.is_current_instance && <span className="bc-run-target-row-tail">now</span>}
              </span>
              {detail && <span className="bc-run-target-row-detail">{detail}</span>}
            </span>
          </button>
        )
      })}
      {limitsError && <div className="bc-run-target-note">Could not read subscription limits: {limitsError}</div>}
    </>
  )
}

function ResendChoice({ checked, onChange, disabled }: { checked: boolean; onChange: (next: boolean) => void; disabled: boolean }) {
  return (
    <label className="bc-handoff-resend">
      <input type="checkbox" checked={checked} disabled={disabled} onChange={event => onChange(event.target.checked)} />
      Send my last message again; it got no answer
    </label>
  )
}

/** The offer over the composer when the provider refused the last turn for a usage
 *  limit: carry the chat on with another model of the same harness when only the model's
 *  limit is reached, on another harness, or anywhere else through the picker. It offers
 *  and never moves the chat by itself. */
export function UsageLimitCard({ controls }: { controls: SessionControls }) {
  const { id, summary } = useActiveSession()
  const status = useSessionStatus(id)
  const refused = !!summary && !isHarnessSubagent(summary) && turnRefusedForUsageLimit(status?.state ?? summary.state, status?.rate_limit)
  const lookup = useSessionHandoffOptions(id, refused, summary?.instanceId, summary?.state)
  // The chat moved and its message did not go: the card would be gone with the refusal,
  // and nothing else would say why no answer comes.
  const [resendError, setResendError] = useState<{ sessionId: string; message: string } | null>(null)

  if (resendError && resendError.sessionId === id && !refused) {
    return (
      <div className="bc-usage-limit" role="alert">
        <p className="bc-usage-limit-text">{notSentAgainText(resendError.message)}</p>
        <div className="bc-usage-limit-actions">
          <button type="button" className="bc-handoff-choice" onClick={() => setResendError(null)}>Dismiss</button>
        </div>
      </div>
    )
  }
  if (!refused || lookup.state === 'loading' || lookup.state === 'not_supported') return null
  if (lookup.state === 'failed') {
    return <div className="bc-usage-limit bc-handoff-error" role="alert">Could not read where this chat can carry on: {lookup.error}</div>
  }
  // The account chats and the orchestrator's own chat choose what they run on elsewhere.
  if (!lookup.options.usage_limit || lookup.options.refused_because) return null
  return <UsageLimitOffer key={id} answer={lookup.options} controls={controls} onResendError={message => setResendError(id ? { sessionId: id, message } : null)} />
}

function UsageLimitOffer({ answer, controls, onResendError }: {
  answer: SessionHandoffOptions
  controls: SessionControls
  onResendError: (message: string) => void
}) {
  const names = useRunsOnNames()
  const suggestions = useMemo(() => handoffSuggestions(answer), [answer])
  const models = useModels(answer.current.harness)
  const otherModels = answer.usage_limit_is_for_model_only ? models.filter(model => model.value !== answer.current.model) : []
  const listedModels = useHarness(answer.current.harness)?.modelList?.models
  const isPersistent = useManagedSession(answer.session_id).session?.harnessConfig?.persistent === true
  const [resend, setResend] = useState(answer.has_unanswered_message === true)
  const [showsEveryChoice, setShowsEveryChoice] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  const busy = controls.handingOff

  const carryOn = (request: { instanceId?: string; model?: string }) => {
    setFailure(null)
    controls.handOff({ ...request, ...(resend ? { resendUnansweredMessage: true } : {}) }).then(
      ({ resendError }) => { if (resendError) onResendError(resendError) },
      error => setFailure(error instanceof Error ? error.message : String(error)),
    )
  }

  return (
    <div className="bc-usage-limit" role="region" aria-label="Usage limit reached">
      <p className="bc-usage-limit-text">{usageLimitText(answer, names)} Carry this chat on elsewhere?</p>
      {answer.has_unanswered_message && !showsEveryChoice && <ResendChoice checked={resend} onChange={setResend} disabled={busy} />}
      <div className="bc-usage-limit-actions">
        {otherModels.length > 0 && (
          <select
            className="bc-ctrl-select"
            value=""
            disabled={busy}
            aria-label={`Carry on with another ${names.harnessLabel(answer.current.harness)} model`}
            onChange={event => { if (event.target.value) carryOn({ model: event.target.value }) }}
          >
            <option value="">Another {names.harnessLabel(answer.current.harness)} model…</option>
            {otherModels.map(model => <option key={model.value} value={model.value} title={model.label}>{model.shortName || model.value}</option>)}
          </select>
        )}
        {suggestions.map(option => (
          <button
            key={option.runs_on.instance_id}
            type="button"
            className="bc-handoff-choice"
            disabled={busy}
            onClick={() => carryOn({ instanceId: option.runs_on.instance_id, ...(option.runs_on.model ? { model: option.runs_on.model } : {}) })}
            {...tooltip(handoffConsequence(answer.current, option, isPersistent && endsPersistentMode(answer.current, option, option.runs_on.model ?? answer.current.model ?? '', listedModels)))}
          >
            {runsOnLabel(option.runs_on, names)}
            {option.runs_on.machine_id !== answer.current.machine_id && ` on ${option.runs_on.machine_name}`}
          </button>
        ))}
        <button type="button" className="bc-handoff-choice" aria-expanded={showsEveryChoice} onClick={() => setShowsEveryChoice(shown => !shown)}>
          {showsEveryChoice ? 'Fewer choices' : 'All choices…'}
        </button>
        {busy && <span className="bc-handoff-note" role="status">Handing off…</span>}
      </div>
      {showsEveryChoice && <SessionHandoffPanel controls={controls} onResendError={onResendError} />}
      {failure && <div className="bc-handoff-error" role="alert">Not handed off: {failure}</div>}
    </div>
  )
}
