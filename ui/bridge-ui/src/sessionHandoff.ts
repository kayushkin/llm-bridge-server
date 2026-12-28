// Handing a chat off: the same chat, carried on by another harness, on another
// machine or by another model. The pure rules behind the lines a change leaves in
// the chat, the picker that asks for one, and the offer made when a usage limit
// stops a turn. What a session can be handed off to is the server's answer
// (`GET /sessions/{id}/handoff-options`); nothing here decides it again.

import { useEffect, useState } from 'react'
import type { SessionHandoffOption, SessionHandoffOptions, SessionRunsOn, StatusRateLimit } from '@kayushkin/llm-bridge-types'
import {
  SESSION_FORKED_SUBTYPE,
  SESSION_HANDED_OFF_SUBTYPE,
  SESSION_HANDOFF_FAILED_SUBTYPE,
  SESSION_MODEL_CHANGED_SUBTYPE,
  readErrorBody,
  type SessionRunChange,
} from '@kayushkin/chat-core'
import { useBridgeConfig } from './context'
import { persistentModeSwitch, speedPicker, type ListedModel } from './harnessModels'
import { formatLocalDateTime } from './subscriptionLimits'

// ── Names ───────────────────────────────────────────────────────────────────

/** How to name a harness and a model: from the harness registry and model-store. */
export interface RunsOnNames {
  /** The registry's label, `Claude Code`; the harness's id when it has none. */
  harnessLabel: (harness: string) => string
  /** model-store's short name, `opus-4.6`; the model's id when it has none. */
  modelName: (model: string) => string
}

/** A harness in a word: the initials of a label of several words (`Claude Code` →
 *  `CC`), and a label of one word whole (`Codex`). */
export function harnessShortLabel(label: string): string {
  const words = label.trim().split(/\s+/)
  return words.length > 1 ? words.map(word => word[0]!.toUpperCase()).join('') : label
}

/** `CC@opus-4.6`, or `CC` when no model is recorded. */
export function runsOnLabel(runsOn: Pick<SessionRunsOn, 'harness' | 'model'>, names: RunsOnNames): string {
  const harness = harnessShortLabel(names.harnessLabel(runsOn.harness))
  return runsOn.model ? `${harness}@${names.modelName(runsOn.model)}` : harness
}

/** ` on laptop` when the machine is another one than `from`'s, else nothing. */
function onAnotherMachine(to: Partial<SessionRunsOn>, from: Partial<SessionRunsOn>): string {
  return to.machine_id !== from.machine_id && to.machine_name ? ` on ${to.machine_name}` : ''
}

// ── The line a change leaves in the chat ────────────────────────────────────

const RUN_CHANGE_SUBTYPES: ReadonlySet<string> = new Set([
  SESSION_HANDED_OFF_SUBTYPE,
  SESSION_MODEL_CHANGED_SUBTYPE,
  SESSION_FORKED_SUBTYPE,
  SESSION_HANDOFF_FAILED_SUBTYPE,
])

/** Whether a system entry of this subtype is drawn as such a line. */
export function isRunChangeSubtype(subtype: string | undefined): subtype is string {
  return subtype !== undefined && RUN_CHANGE_SUBTYPES.has(subtype)
}

export interface RunChangeNotice {
  /** The line itself: `Handoff → CC@opus-4.6 on laptop`. */
  text: string
  /** What it ran on before and why it changed, for the line's tooltip. */
  detail: string
  /** The new session, on a fork. */
  forkedSessionId: string | null
  /** Why the chat moved, in the words of whoever moved it, drawn under the line: the
   *  person did not ask for a move an agent made, so it never hides in a tooltip. */
  reason: string | null
  /** The session whose agent moved it; null when a person did. */
  movedBySessionId: string | null
  /** The settings that changed because the new model does not take them, in the server's
   *  sentences, drawn under the line: nobody asked for these. */
  settingChanges: string | null
  /** The handoff did not happen; `detail` says why and is drawn in full. */
  failed: boolean
}

/** The line for one entry. `text` is the server's own sentence, which stands in for a
 *  change the entry does not carry. */
export function runChangeNotice(
  item: { subtype: string; change?: SessionRunChange; text: string },
  names: RunsOnNames,
): RunChangeNotice {
  const { subtype, change, text } = item
  const settingChanges = change?.setting_changes?.join(' ') || null
  const unexplained = { reason: null, movedBySessionId: null, settingChanges }
  if (subtype === SESSION_HANDOFF_FAILED_SUBTYPE) return { text: 'Handoff failed', detail: text, forkedSessionId: null, ...unexplained, failed: true }
  if (!change) return { text, detail: text, forkedSessionId: null, ...unexplained, failed: false }
  const to = runsOnLabel(change.to, names)
  const machine = onAnotherMachine(change.to, change.from)
  const from = `${runsOnLabel(change.from, names)}${change.from.machine_name ? ` on ${change.from.machine_name}` : ''}`
  switch (subtype) {
    case SESSION_FORKED_SUBTYPE:
      return { text: `Forked to ${to}${machine}`, detail: text, forkedSessionId: change.forked_session_id ?? null, ...unexplained, failed: false }
    case SESSION_MODEL_CHANGED_SUBTYPE:
      return { text: `Model → ${to}`, detail: `Before: ${from}`, forkedSessionId: null, ...unexplained, failed: false }
    default:
      return {
        text: `Handoff → ${to}${machine}`,
        detail: `Before: ${from}${causeText(change.cause)}`,
        forkedSessionId: null,
        reason: change.reason ?? null,
        movedBySessionId: change.requested_by_agent_of_session_id ?? null,
        settingChanges,
        failed: false,
      }
  }
}

function causeText(cause: string | undefined): string {
  switch (cause) {
    case 'usage_limit':
      return ', which had reached its usage limit'
    case 'credits_required':
      return ', which wanted usage credits before it answered'
    default:
      return ''
  }
}

// ── What the picker lists ───────────────────────────────────────────────────

/** One machine in the picker, with each harness the server lists there. */
export interface HandoffMachine {
  machineId: string
  name: string
  isCurrent: boolean
  /** `14 GB free · 2 sessions`, and why it is busy when it is. */
  load: string
  busyBecause: string | null
  /** Why no harness there can take the chat, in the server's words; null when one can. */
  unavailableBecause: string | null
  options: SessionHandoffOption[]
}

/** Whether the chat can run on it: the server names nothing against it, or the chat runs
 *  on it now, where its model can still change. */
export function optionTakesChat(option: SessionHandoffOption): boolean {
  return !!option.is_current_instance || !option.unavailable_because
}

/** The machines a session could go to: the one it runs on first, then those that are
 *  not busy, then the busy ones, each by free memory, and last those where nothing can
 *  take it. */
export function handoffMachines(answer: SessionHandoffOptions): HandoffMachine[] {
  const byMachine = new Map<string, SessionHandoffOption[]>()
  for (const option of answer.options) {
    const machineId = option.runs_on.machine_id ?? ''
    byMachine.set(machineId, [...(byMachine.get(machineId) ?? []), option])
  }
  const machines = [...byMachine].map(([machineId, options]): HandoffMachine => {
    const first = options[0]!
    return {
      machineId,
      name: first.runs_on.machine_name || machineId,
      isCurrent: machineId === (answer.current.machine_id ?? ''),
      load: machineLoadText(first),
      busyBecause: first.busy_because ?? null,
      unavailableBecause: options.some(optionTakesChat)
        ? null
        : [...new Set(options.map(option => option.unavailable_because))].join('; '),
      options,
    }
  })
  const freeMemory = (machine: HandoffMachine) => machine.options[0]!.available_memory_bytes ?? 0
  return machines.sort((a, b) =>
    Number(b.isCurrent) - Number(a.isCurrent)
    || Number(a.unavailableBecause !== null) - Number(b.unavailableBecause !== null)
    || Number(a.busyBecause !== null) - Number(b.busyBecause !== null)
    || freeMemory(b) - freeMemory(a))
}

/** A machine's options as the New session menu orders harnesses: as the registry lists
 *  them, then any it does not list, by id. */
export function optionsInHarnessOrder(options: readonly SessionHandoffOption[], registryOrder: readonly string[]): SessionHandoffOption[] {
  const place = (option: SessionHandoffOption) => {
    const index = registryOrder.indexOf(option.runs_on.harness)
    return index < 0 ? registryOrder.length : index
  }
  return [...options].sort((a, b) => place(a) - place(b) || a.runs_on.harness.localeCompare(b.runs_on.harness))
}

/** What a press on a machine picks there: the harness picked until then, on the chat's
 *  own instance where it has one, since the machine alone is what changed. Null when the
 *  machine cannot run the chat on that harness: the reader picks one there. */
export function optionOnPickedMachine(machine: HandoffMachine, harness: string | undefined): SessionHandoffOption | null {
  const takers = machine.options.filter(option => option.runs_on.harness === harness && optionTakesChat(option))
  return takers.find(option => option.is_current_instance) ?? takers[0] ?? null
}

/** What a harness row says under its name: what stands in its way, which limit is used
 *  up there, or that the chat ran on it before. */
export function handoffOptionDetail(option: SessionHandoffOption): string {
  return [
    option.unavailable_because,
    option.usage_limit_reached,
    option.carries_on_earlier_conversation ? 'ran this chat before' : '',
  ].filter(Boolean).join(' · ')
}

/** `14 GB free · 2 sessions`. Memory nobody measured is left out. */
export function machineLoadText(option: Pick<SessionHandoffOption, 'available_memory_bytes' | 'sessions'>): string {
  const parts: string[] = []
  if (option.available_memory_bytes) parts.push(`${memoryText(option.available_memory_bytes)} free`)
  parts.push(option.sessions === 1 ? '1 session' : `${option.sessions} sessions`)
  return parts.join(' · ')
}

function memoryText(bytes: number): string {
  const gigabytes = bytes / 1024 ** 3
  return `${gigabytes >= 10 ? gigabytes.toFixed(0) : gigabytes.toFixed(1)} GB`
}

/** What a pick asks for, or null when it changes nothing. The model is always named, so
 *  the chat runs on the one the button showed. */
export function handoffRequest(
  current: SessionRunsOn,
  option: SessionHandoffOption,
  model: string,
  resendUnansweredMessage: boolean,
): { instanceId?: string; model?: string; resendUnansweredMessage?: boolean } | null {
  if (option.is_current_instance && model === (current.model ?? '')) return null
  return {
    ...(option.is_current_instance ? {} : { instanceId: option.runs_on.instance_id }),
    ...(model ? { model } : {}),
    ...(resendUnansweredMessage ? { resendUnansweredMessage: true } : {}),
  }
}

/** What the picker's button does, in its own words. */
export function handoffButtonText(current: SessionRunsOn, option: SessionHandoffOption, model: string, names: RunsOnNames): string {
  if (option.is_current_instance) return model ? `Switch to ${names.modelName(model)}` : 'Switch the model'
  return `Hand off to ${runsOnLabel({ ...option.runs_on, model }, names)}${onAnotherMachine(option.runs_on, current)}`
}

/** The settings a chat has on that a handoff may end. */
export interface SettingsAtStake {
  persistent?: boolean
  serviceTier?: string
}

/** What a pick ends, a sentence for each: another harness starts without persistent mode
 *  and at standard speed, and the same one keeps them only on a model that has them. */
export function settingsEndedByHandoff(chat: SettingsAtStake, current: SessionRunsOn, option: SessionHandoffOption, model: string, listedModels: readonly ListedModel[] | undefined): string[] {
  const anotherHarness = option.runs_on.harness !== current.harness
  const ended: string[] = []
  if (chat.persistent && (anotherHarness || persistentModeSwitch(listedModels, model)?.unavailableBecause !== null)) ended.push('Persistent mode goes off.')
  if (chat.serviceTier && (anotherHarness || !speedPicker(listedModels, model)?.tiers.some((tier) => tier.id === chat.serviceTier))) ended.push('The speed goes back to standard.')
  return ended
}

/** What the reader should know about a pick before pressing the button. */
export function handoffConsequence(current: SessionRunsOn, option: SessionHandoffOption, settingsEnded: readonly string[]): string {
  return [whoCarriesOn(current, option), ...settingsEnded].join(' ')
}

function whoCarriesOn(current: SessionRunsOn, option: SessionHandoffOption): string {
  if (option.is_current_instance) return 'The same agent carries on with the other model.'
  const told = option.carries_on_earlier_conversation
    ? 'It carries on the conversation it left there and is told what was said since.'
    : 'A new agent carries on here and is told what this chat said.'
  if (option.runs_on.machine_id === current.machine_id) return `${told} It works in the same folder.`
  return `${told} It works in that machine's own copy of the repository, if it has one, so changes not yet pushed stay on ${current.machine_name || 'this machine'}.`
}

// ── The offer when a usage limit stops a turn ───────────────────────────────

/** Whether the session's last turn was refused for a usage limit: what the server
 *  checks before it calls a handoff one for a usage limit. */
export function turnRefusedForUsageLimit(
  state: string | undefined,
  rateLimit: { status?: string } | undefined,
): boolean {
  return state === 'error' && rateLimit?.status === 'rejected'
}

/** `fable-5.2 reached its usage limit. It resets Mon Dec 28, 12:00 PM.` */
export function usageLimitText(answer: SessionHandoffOptions, names: RunsOnNames, timeZone?: string): string {
  const limit = answer.usage_limit
  if (!limit) return ''
  const harness = names.harnessLabel(answer.current.harness)
  const model = answer.current.model ? names.modelName(answer.current.model) : ''
  const resets = limit.resets_at ? ` It resets ${formatLocalDateTime(limit.resets_at, timeZone)}.` : ''
  if (limit.limit_type === 'credits_required') return `${harness} wants usage credits before it answers${model ? ` as ${model}` : ''}.${resets}`
  if (answer.usage_limit_is_for_model_only && model) return `${model} reached its usage limit on ${harness}. Other models there still answer.${resets}`
  return `${harness} reached its ${limitWindowWords(limit)}.${resets}`
}

function limitWindowWords(limit: StatusRateLimit): string {
  return limit.limit_type ? `${limit.limit_type.replace(/_/g, ' ')} limit` : 'usage limit'
}

/** Where the chat can carry on now, one per harness: an instance that can take it and
 *  whose subscription is not used up. For each harness, the machine the chat is on when
 *  it has one there, since its folder and unpushed changes are there; else the machine
 *  that is not busy and has the most free memory. */
export function handoffSuggestions(answer: SessionHandoffOptions): SessionHandoffOption[] {
  const byHarness = new Map<string, SessionHandoffOption>()
  for (const machine of handoffMachines(answer)) {
    for (const option of machine.options) {
      if (option.is_current_instance || option.unavailable_because || option.usage_limit_reached) continue
      if (!byHarness.has(option.runs_on.harness)) byHarness.set(option.runs_on.harness, option)
    }
  }
  return [...byHarness.values()]
}

// ── Reading the options ─────────────────────────────────────────────────────

export type SessionHandoffOptionsLookup =
  | { state: 'loading' }
  | { state: 'found'; options: SessionHandoffOptions }
  /** A connected server from before handoffs. */
  | { state: 'not_supported' }
  | { state: 'failed'; error: string }

/** Reads the answer of `GET /sessions/{id}/handoff-options`. A server without the route
 *  answers a 404 or 403 that names no session. */
export async function readHandoffOptionsAnswer(response: Response): Promise<Exclude<SessionHandoffOptionsLookup, { state: 'loading' | 'failed' }>> {
  if (response.ok) return { state: 'found', options: await response.json() as SessionHandoffOptions }
  const text = await response.text()
  if (response.status === 404 && !text.includes('session_not_found')) return { state: 'not_supported' }
  if (response.status === 403 && text.includes('route_not_classified')) return { state: 'not_supported' }
  throw new Error(await readErrorBody({ text: async () => text }) || `HTTP ${response.status}`)
}

/** The options of one session, read when `wanted`, and again when what it runs on or
 *  its state changes, since a session that works cannot be handed off. */
export function useSessionHandoffOptions(
  sessionId: string | null,
  wanted: boolean,
  instanceId: string | undefined,
  sessionState: string | undefined,
): SessionHandoffOptionsLookup {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const [answer, setAnswer] = useState<{ sessionId: string; lookup: SessionHandoffOptionsLookup } | null>(null)
  useEffect(() => {
    if (!sessionId || !wanted) return
    let canceled = false
    fetchFn(`${basePath}/sessions/${encodeURIComponent(sessionId)}/handoff-options`)
      .then(readHandoffOptionsAnswer)
      .then(lookup => { if (!canceled) setAnswer({ sessionId, lookup }) })
      .catch(error => { if (!canceled) setAnswer({ sessionId, lookup: { state: 'failed', error: error instanceof Error ? error.message : String(error) } }) })
    return () => { canceled = true }
  }, [sessionId, wanted, instanceId, sessionState, fetchFn, basePath])
  return answer !== null && answer.sessionId === sessionId ? answer.lookup : { state: 'loading' }
}
