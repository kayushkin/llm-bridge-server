import { describe, expect, it } from 'vitest'
import type { SessionHandoffOption, SessionHandoffOptions, SessionRunsOn } from '@kayushkin/llm-bridge-types'
import {
  handoffButtonText,
  handoffConsequence,
  handoffMachines,
  handoffOptionDetail,
  handoffRequest,
  handoffSuggestions,
  harnessShortLabel,
  machineLoadText,
  optionOnPickedMachine,
  optionsInHarnessOrder,
  readHandoffOptionsAnswer,
  runChangeNotice,
  runsOnLabel,
  settingsEndedByHandoff,
  turnRefusedForUsageLimit,
  usageLimitText,
  type RunsOnNames,
} from '../src/sessionHandoff'

const names: RunsOnNames = {
  harnessLabel: harness => ({ claude_code: 'Claude Code', codex: 'Codex' })[harness] ?? harness,
  modelName: model => ({ 'claude-opus-4-6': 'opus-4.6', 'claude-fable-5-2': 'fable-5.2' })[model] ?? model,
}

const GIGABYTE = 1024 ** 3

const serverClaude: SessionRunsOn = { harness: 'claude_code', instance_id: 'inst_1', machine_id: 'm_server', machine_name: 'server', model: 'claude-fable-5-2' }
const serverCodex: SessionRunsOn = { harness: 'codex', instance_id: 'inst_2', machine_id: 'm_server', machine_name: 'server', model: 'gpt-6-astra' }
const laptopClaude: SessionRunsOn = { harness: 'claude_code', instance_id: 'inst_3', machine_id: 'm_laptop', machine_name: 'laptop', model: 'claude-opus-4-6' }
const laptopCodex: SessionRunsOn = { harness: 'codex', instance_id: 'inst_4', machine_id: 'm_laptop', machine_name: 'laptop', model: 'gpt-6-astra' }
const desktopCodex: SessionRunsOn = { harness: 'codex', instance_id: 'inst_5', machine_id: 'm_desktop', machine_name: 'desktop', model: 'gpt-6-astra' }

const option = (runsOn: SessionRunsOn, more: Partial<SessionHandoffOption> = {}): SessionHandoffOption => ({ runs_on: runsOn, sessions: 0, ...more })
const answer = (options: SessionHandoffOption[], more: Partial<SessionHandoffOptions> = {}): SessionHandoffOptions => ({
  session_id: 'br_1', current: serverClaude, options, ...more,
})

describe('the names a chat gives what it runs on', () => {
  it('writes a harness of several words by its initials and one of a single word whole', () => {
    expect(harnessShortLabel('Claude Code')).toBe('CC')
    expect(harnessShortLabel('Codex')).toBe('Codex')
  })

  it('joins the harness and the model, and leaves out a model nobody recorded', () => {
    expect(runsOnLabel(laptopClaude, names)).toBe('CC@opus-4.6')
    expect(runsOnLabel({ harness: 'codex' }, names)).toBe('Codex')
    expect(runsOnLabel({ harness: 'unknown_one', model: 'model-x' }, names)).toBe('unknown_one@model-x')
  })
})

describe('the line a change leaves in the chat', () => {
  it('names the machine only when the chat moved to another one', () => {
    const moved = runChangeNotice({ subtype: 'session_handed_off', text: '', change: { from: serverCodex, to: laptopClaude, cause: 'requested' } }, names)
    expect(moved.text).toBe('Handoff → CC@opus-4.6 on laptop')
    expect(moved.detail).toBe('Before: Codex@gpt-6-astra on server')
    const sameMachine = runChangeNotice({ subtype: 'session_handed_off', text: '', change: { from: serverClaude, to: serverCodex, cause: 'usage_limit' } }, names)
    expect(sameMachine.text).toBe('Handoff → Codex@gpt-6-astra')
    expect(sameMachine.detail).toBe('Before: CC@fable-5.2 on server, which had reached its usage limit')
  })

  it('says who moved the chat and why, when an agent did', () => {
    const moved = runChangeNotice({
      subtype: 'session_handed_off', text: '',
      change: { from: serverClaude, to: laptopClaude, cause: 'requested', reason: 'Its builds keep server busy.', requested_by_agent_of_session_id: 'br_9' },
    }, names)
    expect(moved).toMatchObject({ reason: 'Its builds keep server busy.', movedBySessionId: 'br_9' })
    const byAPerson = runChangeNotice({ subtype: 'session_handed_off', text: '', change: { from: serverClaude, to: laptopClaude, cause: 'requested' } }, names)
    expect(byAPerson).toMatchObject({ reason: null, movedBySessionId: null })
  })

  it('says a model change as one', () => {
    const notice = runChangeNotice({ subtype: 'session_model_changed', text: '', change: { from: serverClaude, to: { ...serverClaude, model: 'claude-opus-4-6' } } }, names)
    expect(notice).toMatchObject({ text: 'Model → CC@opus-4.6', settingChanges: null })
  })

  it('states the settings the new model does not take', () => {
    const change = { from: serverCodex, to: { ...serverCodex, model: 'gpt-6-luna' }, setting_changes: ['Persistent mode went off.', 'The effort went from ultra to high.'] }
    for (const subtype of ['session_model_changed', 'session_handed_off']) {
      expect(runChangeNotice({ subtype, text: '', change }, names).settingChanges).toBe('Persistent mode went off. The effort went from ultra to high.')
    }
  })

  it('names the session a fork made', () => {
    const notice = runChangeNotice({ subtype: 'session_forked', text: 'Forked.', change: { from: serverClaude, to: serverClaude, forked_session_id: 'br_2' } }, names)
    expect(notice).toMatchObject({ text: 'Forked to CC@fable-5.2', forkedSessionId: 'br_2', failed: false })
  })

  it('states why a handoff failed, and the server\'s own sentence for a change it does not carry', () => {
    expect(runChangeNotice({ subtype: 'session_handoff_failed', text: 'laptop is not connected' }, names))
      .toMatchObject({ text: 'Handoff failed', detail: 'laptop is not connected', failed: true })
    expect(runChangeNotice({ subtype: 'session_handed_off', text: 'Handed off from A to B.' }, names).text).toBe('Handed off from A to B.')
  })
})

describe('what the picker lists', () => {
  it('puts the chat\'s own machine first, then the ones that are not busy by free memory, then those nothing can go to', () => {
    const away: SessionRunsOn = { ...laptopClaude, instance_id: 'inst_6', machine_id: 'm_away', machine_name: 'away' }
    const machines = handoffMachines(answer([
      option(away, { unavailable_because: 'its runner is not connected' }),
      option({ ...away, instance_id: 'inst_7', harness: 'codex' }, { unavailable_because: 'its runner is not connected' }),
      option(desktopCodex, { available_memory_bytes: 40 * GIGABYTE, busy_because: 'it averaged 93% CPU over the last 5 minutes' }),
      option(laptopClaude, { available_memory_bytes: 9 * GIGABYTE }),
      option({ ...laptopCodex, machine_id: 'm_tower', machine_name: 'tower' }, { available_memory_bytes: 20 * GIGABYTE }),
      option(serverClaude, { is_current_instance: true, available_memory_bytes: 2 * GIGABYTE, sessions: 7 }),
      option(serverCodex, { available_memory_bytes: 2 * GIGABYTE, sessions: 7 }),
      option(laptopCodex, { unavailable_because: 'codex is signed out there' }),
    ]))
    expect(machines.map(machine => machine.name)).toEqual(['server', 'tower', 'laptop', 'desktop', 'away'])
    expect(machines[0]!.options.map(o => o.runs_on.harness)).toEqual(['claude_code', 'codex'])
    // One harness there can take the chat, so the machine can; the other says why it cannot.
    expect(machines[2]!.unavailableBecause).toBeNull()
    expect(handoffOptionDetail(machines[2]!.options[1]!)).toBe('codex is signed out there')
    expect(machines[3]!.busyBecause).toContain('93% CPU')
    expect(machines[4]!.unavailableBecause).toBe('its runner is not connected')
  })

  it('keeps the instance the chat runs on open even when it is gone, so its model can still be changed', () => {
    const machines = handoffMachines(answer([option(serverClaude, { is_current_instance: true, unavailable_because: 'not connected' })]))
    expect(machines).toHaveLength(1)
    expect(machines[0]!.unavailableBecause).toBeNull()
  })

  it('orders a machine\'s harnesses as the registry does, then the ones it does not list', () => {
    const listed = optionsInHarnessOrder([
      option({ ...serverCodex, harness: 'devin' }),
      option(serverCodex),
      option({ ...serverCodex, harness: 'cline' }),
      option(serverClaude),
    ], ['claude_code', 'codex'])
    expect(listed.map(o => o.runs_on.harness)).toEqual(['claude_code', 'codex', 'cline', 'devin'])
  })

  it('keeps the harness when another machine is picked, and picks none where it cannot run', () => {
    const [server, laptop, desktop] = handoffMachines(answer([
      option({ ...serverClaude, instance_id: 'inst_0' }),
      option(serverClaude, { is_current_instance: true }),
      option(laptopClaude, { unavailable_because: 'signed out' }),
      option(laptopCodex, { available_memory_bytes: 9 * GIGABYTE }),
      option(desktopCodex),
    ]))
    expect(optionOnPickedMachine(server!, 'claude_code')?.runs_on.instance_id).toBe('inst_1')
    expect(optionOnPickedMachine(laptop!, 'claude_code')).toBeNull()
    expect(optionOnPickedMachine(desktop!, 'codex')?.runs_on.instance_id).toBe('inst_5')
  })

  it('says under a harness which limit is used up and that the chat ran there before', () => {
    expect(handoffOptionDetail(option(serverCodex, { usage_limit_reached: 'weekly limit at 100%', carries_on_earlier_conversation: true })))
      .toBe('weekly limit at 100% · ran this chat before')
    expect(handoffOptionDetail(option(serverCodex))).toBe('')
  })

  it('says how loaded a machine is, leaving out memory nobody measured', () => {
    expect(machineLoadText({ available_memory_bytes: 14.2 * GIGABYTE, sessions: 1 })).toBe('14 GB free · 1 session')
    expect(machineLoadText({ available_memory_bytes: 2.46 * GIGABYTE, sessions: 3 })).toBe('2.5 GB free · 3 sessions')
    expect(machineLoadText({ sessions: 0 })).toBe('0 sessions')
  })

  it('asks for nothing when nothing would change, and always names the model it shows', () => {
    const here = option(serverClaude, { is_current_instance: true })
    expect(handoffRequest(serverClaude, here, 'claude-fable-5-2', false)).toBeNull()
    expect(handoffRequest(serverClaude, here, 'claude-opus-4-6', true)).toEqual({ model: 'claude-opus-4-6', resendUnansweredMessage: true })
    expect(handoffRequest(serverClaude, option(laptopCodex), 'gpt-6-astra', false)).toEqual({ instanceId: 'inst_4', model: 'gpt-6-astra' })
  })

  it('says on the button and under it what will happen', () => {
    expect(handoffButtonText(serverClaude, option(serverClaude, { is_current_instance: true }), 'claude-opus-4-6', names)).toBe('Switch to opus-4.6')
    expect(handoffButtonText(serverClaude, option(laptopCodex), 'gpt-6-astra', names)).toBe('Hand off to Codex@gpt-6-astra on laptop')
    expect(handoffConsequence(serverClaude, option(serverCodex), [])).toContain('same folder')
    expect(handoffConsequence(serverClaude, option(laptopCodex), [])).toContain('stay on server')
    expect(handoffConsequence(serverCodex, option(laptopClaude, { carries_on_earlier_conversation: true }), [])).toContain('carries on the conversation it left')
  })

  it('says which settings end: on another harness, and on a model without them', () => {
    const tiers = [{ id: 'priority', name: 'Fast', outsidePlan: false }]
    const listed = [
      { id: 'gpt-6-astra', name: 'Astra', efforts: [], supportsPersistent: true, serviceTiers: tiers },
      { id: 'gpt-6-luna', name: 'Luna', efforts: [], supportsPersistent: false, serviceTiers: [] },
    ]
    const chat = { persistent: true, serviceTier: 'priority' }
    const both = ['Persistent mode goes off.', 'The speed goes back to standard.']
    expect(settingsEndedByHandoff(chat, serverCodex, option(serverClaude), 'claude-fable-5-2', undefined)).toEqual(both)
    expect(settingsEndedByHandoff(chat, serverCodex, option(serverCodex, { is_current_instance: true }), 'gpt-6-luna', listed)).toEqual(both)
    expect(settingsEndedByHandoff(chat, serverCodex, option(laptopCodex), 'gpt-6-astra', listed)).toEqual([])
    expect(settingsEndedByHandoff({}, serverCodex, option(serverClaude), 'claude-fable-5-2', undefined)).toEqual([])
    expect(handoffConsequence(serverCodex, option(serverClaude), both)).toMatch(/\. Persistent mode goes off\. The speed goes back to standard\.$/)
  })
})

describe('the offer when a usage limit stops a turn', () => {
  it('is made for a turn that ended refused, and not for a warning or a turn that still runs', () => {
    expect(turnRefusedForUsageLimit('error', { status: 'rejected' })).toBe(true)
    expect(turnRefusedForUsageLimit('error', { status: 'allowed_warning' })).toBe(false)
    expect(turnRefusedForUsageLimit('idle', { status: 'rejected' })).toBe(false)
    expect(turnRefusedForUsageLimit('error', undefined)).toBe(false)
  })

  it('says which limit it was and when it resets', () => {
    const resetsAt = Date.UTC(2026, 11, 28, 20, 0) / 1000
    expect(usageLimitText(answer([], { usage_limit: { status: 'rejected', limit_type: 'five_hour', resets_at: resetsAt } }), names, 'America/New_York'))
      .toBe('Claude Code reached its five hour limit. It resets Mon Dec 28, 3:00 PM.')
    expect(usageLimitText(answer([], { usage_limit: { status: 'rejected', limit_type: 'seven_day_fable' }, usage_limit_is_for_model_only: true }), names))
      .toBe('fable-5.2 reached its usage limit on Claude Code. Other models there still answer.')
    expect(usageLimitText(answer([], { usage_limit: { status: 'rejected' } }), names)).toBe('Claude Code reached its usage limit.')
    expect(usageLimitText(answer([], { usage_limit: { status: 'rejected', limit_type: 'credits_required' } }), names))
      .toBe('Claude Code wants usage credits before it answers as fable-5.2.')
  })

  it('suggests one place per harness, on the chat\'s own machine where it can', () => {
    const suggestions = handoffSuggestions(answer([
      option(serverClaude, { is_current_instance: true, usage_limit_reached: 'five hour limit reached' }),
      option(laptopCodex, { available_memory_bytes: 30 * GIGABYTE }),
      option(serverCodex, { available_memory_bytes: 2 * GIGABYTE }),
      option(laptopClaude, { usage_limit_reached: 'five hour limit reached' }),
    ]))
    expect(suggestions.map(o => o.runs_on.instance_id)).toEqual(['inst_2'])
  })

  it('passes over a harness whose limit is reached or that cannot take the chat', () => {
    expect(handoffSuggestions(answer([
      option(serverCodex, { usage_limit_reached: 'weekly limit at 100%' }),
      option(laptopCodex, { unavailable_because: 'not connected' }),
    ]))).toEqual([])
  })
})

describe('reading what a chat can be handed off to', () => {
  const response = (status: number, body: string) => new Response(body, { status })

  it('tells a server without handoffs from a chat that does not exist', async () => {
    expect(await readHandoffOptionsAnswer(response(404, '404 page not found'))).toEqual({ state: 'not_supported' })
    expect(await readHandoffOptionsAnswer(response(403, '{"error":"route_not_classified"}'))).toEqual({ state: 'not_supported' })
    await expect(readHandoffOptionsAnswer(response(404, '{"error":"session_not_found"}'))).rejects.toThrow('session_not_found')
    await expect(readHandoffOptionsAnswer(response(500, ''))).rejects.toThrow('HTTP 500')
  })
})
