import { useMemo, useState } from 'react'
import { isHarnessSubagent, useActiveSession, useModels, useSessionStatus, type useSessionControls } from '@kayushkin/chat-core'
import type { SessionHandoffOption, SessionHandoffOptions } from '@kayushkin/llm-bridge-types'
import { tooltip } from '../../tooltip'
import {
  handoffButtonText,
  handoffConsequence,
  handoffMachines,
  handoffRequest,
  handoffSuggestions,
  runsOnLabel,
  turnRefusedForUsageLimit,
  usageLimitText,
  useSessionHandoffOptions,
  type HandoffMachine,
} from '../../sessionHandoff'
import { useBridgeHarnesses } from '../../useBridgeHarnesses'
import { useRunsOnNames } from '../../useRunsOnNames'

type SessionControls = ReturnType<typeof useSessionControls>

const NOT_SUPPORTED_TEXT = 'This server cannot hand a chat off yet.'

/** The picker: which machine, harness and model carries this chat on. The header's
 *  harness sticker opens it, the session settings hold it (the phone's way in), and the
 *  usage-limit card draws it for every choice beyond its own. `onDone` is called when
 *  the chat was handed off and nothing is left to say; a message that was then not sent
 *  again goes to `onResendError`, and is stated here when there is none. */
export function SessionHandoffPanel({ controls, onDone, onResendError }: {
  controls: SessionControls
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
        <HandoffPicker key={`${id} ${lookup.options.current.instance_id} ${lookup.options.current.model}`} answer={lookup.options} controls={controls} onHandedOff={handedOff} />
      )}
      {notSentAgain && <div className="bc-handoff-error" role="alert">{notSentAgainText(notSentAgain)}</div>}
    </div>
  )
}

function notSentAgainText(resendError: string): string {
  return `The chat was handed off, but your last message was not sent again: ${resendError}`
}

function HandoffPicker({ answer, controls, onHandedOff }: {
  answer: SessionHandoffOptions
  controls: SessionControls
  onHandedOff: (resendError: string | null) => void
}) {
  const names = useRunsOnNames()
  const { machines, unavailable } = useMemo(() => handoffMachines(answer), [answer])
  const options = machines.flatMap(machine => machine.options)
  const [pickedInstanceId, setPickedInstanceId] = useState(answer.current.instance_id)
  const [pickedModel, setPickedModel] = useState<string | null>(null)
  const [resend, setResend] = useState(answer.has_unanswered_message === true)
  const [failure, setFailure] = useState<string | null>(null)

  const picked = options.find(option => option.runs_on.instance_id === pickedInstanceId) ?? options[0]
  const models = useModels(picked?.runs_on.harness ?? null)
  if (!picked) return <div className="bc-handoff-note">No machine can take this chat now.</div>

  // The model the chat runs on now, or the one the server would give it over there,
  // until another is picked.
  const model = pickedModel ?? (picked.is_current_instance ? answer.current.model : picked.runs_on.model) ?? ''
  const request = handoffRequest(answer.current, picked, model, resend)
  const busy = controls.handingOff
  const pick = (option: SessionHandoffOption) => {
    setPickedInstanceId(option.runs_on.instance_id)
    setPickedModel(null)
    setFailure(null)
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
      <div role="radiogroup" aria-label="Machine and harness" className="bc-handoff-machines">
        {machines.map(machine => (
          <HandoffMachineRow key={machine.machineId} machine={machine} pickedInstanceId={picked.runs_on.instance_id} onPick={pick} />
        ))}
      </div>
      {unavailable.length > 0 && (
        <details className="bc-handoff-unavailable">
          <summary>Cannot take it now ({unavailable.length})</summary>
          <ul>
            {unavailable.map(option => (
              <li key={option.runs_on.instance_id}>
                {names.harnessLabel(option.runs_on.harness)} on {option.runs_on.machine_name}: {option.unavailable_because}
              </li>
            ))}
          </ul>
        </details>
      )}
      {(models.length > 0 || model) && (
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
      {request && <p className="bc-handoff-consequence">{handoffConsequence(answer.current, picked)}</p>}
      <button type="button" className="bc-handoff-submit" onClick={submit} disabled={!request || busy || !!answer.refused_because}>
        {busy ? 'Handing off…' : request ? handoffButtonText(answer.current, picked, model, names) : 'Pick another machine, harness or model'}
      </button>
      {failure && <div className="bc-handoff-error" role="alert">Not handed off: {failure}</div>}
    </>
  )
}

/** A machine, how loaded it is, and a button for each harness the chat could run on
 *  there. */
function HandoffMachineRow({ machine, pickedInstanceId, onPick }: {
  machine: HandoffMachine
  pickedInstanceId: string | undefined
  onPick: (option: SessionHandoffOption) => void
}) {
  const { harnessMap, basePath } = useBridgeHarnesses()
  return (
    <div className="bc-handoff-machine" data-current={machine.isCurrent || undefined} data-machine={machine.machineId}>
      <span className="bc-handoff-machine-name">{machine.name}</span>
      <span className="bc-handoff-machine-load">
        {machine.load}
        {machine.busyBecause && <span className="bc-handoff-busy" {...tooltip(machine.busyBecause)}> · busy</span>}
      </span>
      <span className="bc-handoff-harnesses">
        {machine.options.map(option => {
          const info = harnessMap.get(option.runs_on.harness)
          const label = info?.label || option.runs_on.harness
          const notes = [
            option.is_current_instance ? 'runs this chat now' : null,
            option.usage_limit_reached ?? null,
            option.carries_on_earlier_conversation ? 'ran this chat before' : null,
          ].filter(Boolean)
          return (
            <button
              key={option.runs_on.instance_id}
              type="button"
              role="radio"
              aria-checked={option.runs_on.instance_id === pickedInstanceId}
              aria-label={`${label} on ${machine.name}${notes.length > 0 ? `, ${notes.join(', ')}` : ''}`}
              className="bc-handoff-harness"
              onClick={() => onPick(option)}
              {...tooltip(notes.join('\n') || null)}
            >
              {info?.image ? <img src={`${basePath}${info.image}`} alt="" /> : info?.emoji ? <span aria-hidden>{info.emoji}</span> : null}
              <span>{label}</span>
              {option.is_current_instance && <span className="bc-handoff-tail">now</span>}
              {option.usage_limit_reached && <span className="bc-handoff-tail bc-handoff-tail-limit">limit reached</span>}
            </button>
          )
        })}
      </span>
    </div>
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
            {...tooltip(handoffConsequence(answer.current, option))}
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
