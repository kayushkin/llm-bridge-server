// What the chat's New session menu lists. Under "Recent", the targets used
// before the one the New button holds. Then two panes: every machine on the
// left, under the name of the server it belongs to (this server first, then
// every server it is connected to), and the harnesses on the right. Picking a
// machine and then a harness starts the session; any harness can be started on
// any machine that has its wrapper, and the server makes the instance when the
// machine has none.
//
// A connected server's instances, machines and harness registry are its own,
// read through this server's proxy for the connection; nothing here mixes
// them with this server's. The pure rules the menu draws from.

import type { HarnessInfo, Instance, Machine, MachineHarnesses } from '@kayushkin/llm-bridge-types'
import type { MachineKind } from './machineStats'
import { thisServerLabel, type ConnectedServerListing } from './serverListings'
import { harnessSubscriptionUse, whySubscriptionIsUsedUp, type HarnessSubscriptionUse, type LimitsResponse } from './subscriptionLimits'

/** Which servers the menu shows: every one (the New button's caret), or one
 *  (the + on that server's folder in the sidebar). */
export type NewSessionMenuScope =
  | { kind: 'all' }
  | { kind: 'this-server' }
  | { kind: 'connected-server'; connectionId: string }

export interface NewSessionMenuServer {
  /** Stable key: `this-server`, or the connection id. */
  key: string
  label: string
  /** Null for this server. */
  connectionId: string | null
  /** Why nothing can be started there now, or null. */
  blockedReason: string | null
}

export const THIS_SERVER_MENU_KEY = 'this-server'

/** The servers under the menu's headings, in order: this server first, then
 *  the connected servers in the sidebar's order. A server that cannot be
 *  read stays listed with its reason, so it does not vanish from the menu
 *  while it is offline. */
export function newSessionMenuServers(
  thisServerName: string | null,
  connectedServers: readonly ConnectedServerListing[],
  scope: NewSessionMenuScope,
): NewSessionMenuServer[] {
  const thisServer: NewSessionMenuServer = {
    key: THIS_SERVER_MENU_KEY,
    label: thisServerLabel(thisServerName),
    connectionId: null,
    blockedReason: null,
  }
  const others: NewSessionMenuServer[] = connectedServers.map(folder => ({
    key: folder.connectionId,
    label: folder.label,
    connectionId: folder.connectionId,
    blockedReason: folder.blockedReason,
  }))
  switch (scope.kind) {
    case 'this-server':
      return [thisServer]
    case 'connected-server':
      return others.filter(server => server.connectionId === scope.connectionId)
    case 'all':
      return [thisServer, ...others]
  }
}

// ── Machines: the left pane ─────────────────────────────────────────────────

export interface NewSessionMachineRow {
  machineId: string
  name: string
  /** The machine's own emoji from the registry, or null when it has none. */
  emoji: string | null
  /** Laptop, desktop or server, for its picture; null for a machine that has
   *  never sent a reading. */
  kind: MachineKind | null
  /** Its runner is not connected now, so nothing can start there. */
  off: boolean
}

/** One server's machines, in the order its registry lists them. `off` comes
 *  from `GET /machines/harnesses`; with no answer from that route no machine
 *  is called off, because nothing said so. */
export function newSessionMachineRows(
  machines: readonly Machine[],
  machineHarnesses: readonly MachineHarnesses[] | null,
  kindOfMachine: ReadonlyMap<string, MachineKind>,
): NewSessionMachineRow[] {
  const off = new Set((machineHarnesses ?? []).filter(entry => entry.runner_connected === false).map(entry => entry.machine_id))
  return machines.map(machine => ({
    machineId: machine.id,
    name: machine.name,
    emoji: machine.emoji || null,
    kind: kindOfMachine.get(machine.id) ?? null,
    off: off.has(machine.id),
  }))
}

/** The machine the menu opens on for one server: the machine of the instance
 *  the New button holds, when it is one of these and can start something; else
 *  the first that can. Null when none can. */
export function defaultNewSessionMachineId(
  rows: readonly NewSessionMachineRow[],
  lastInstance: Pick<Instance, 'machine_id'> | undefined,
): string | null {
  const usable = rows.filter(row => !row.off)
  const last = lastInstance ? usable.find(row => row.machineId === lastInstance.machine_id) : undefined
  return (last ?? usable[0])?.machineId ?? null
}

// ── Harnesses: the right pane ───────────────────────────────────────────────

/** What a click on a harness row does: start on an instance that is there, or
 *  ask the server for the instance first (it makes one). Null when the row is
 *  dimmed, with the reason in `whyNot`. */
export type NewSessionHarnessStart =
  | { kind: 'instance'; instanceId: string }
  | { kind: 'find-or-create-instance' }

export interface NewSessionHarnessRow {
  harness: string
  start: NewSessionHarnessStart | null
  whyNot: string | null
  /** How much of the subscription the harness bills is used, or null when it
   *  bills none or usage-store has not said. */
  use: HarnessSubscriptionUse | null
}

/** The harness rows for one machine of a server.
 *
 *  Listed: every harness with an enabled instance somewhere on that server,
 *  in the registry's order (a harness the registry does not list comes last,
 *  by id). Not every harness the registry knows: a server reports a wrapper
 *  as installed for harnesses nobody uses, and those would bury the few that
 *  are.
 *
 *  For each: dimmed when the machine's runner is not connected, or when the
 *  machine is known not to have the wrapper. Else it starts on the machine's
 *  enabled instance of that harness (the first by name). With no enabled
 *  instance: dimmed when the only ones are switched off, since that switch is
 *  the operator's; else the server is asked for the instance, when it said
 *  what machines have (`machineHarnesses` not null) and so has the route.
 *
 *  A harness whose subscription usage-store reports used up is dimmed on
 *  every machine that could otherwise start it, saying when it resets
 *  (`harnessSubscriptionUse`). */
export function newSessionHarnessRows(args: {
  machine: Pick<Machine, 'id' | 'name'>
  instances: readonly Instance[]
  harnesses: readonly HarnessInfo[]
  machineHarnesses: readonly MachineHarnesses[] | null
  limits: LimitsResponse | null
  nowSeconds: number
}): NewSessionHarnessRow[] {
  const { machine, instances, harnesses, machineHarnesses, limits, nowSeconds } = args
  const state = machineHarnesses?.find(entry => entry.machine_id === machine.id)
  const infoOf = (name: string) => harnesses.find(info => info.name === name)
  const labelOf = (name: string) => infoOf(name)?.label || name

  return harnessesInUse(instances, harnesses).map((harness): NewSessionHarnessRow => {
    const use = harnessSubscriptionUse(infoOf(harness), limits, nowSeconds)
    const dim = (whyNot: string): NewSessionHarnessRow => ({ harness, start: null, whyNot, use })
    if (state?.runner_connected === false) return dim(`${machine.name} is not connected`)
    if (state?.harnesses_known && !(state.harnesses as readonly string[]).includes(harness)) {
      return dim(`${machine.name} does not have ${labelOf(harness)}`)
    }
    const usedUp = whySubscriptionIsUsedUp(labelOf(harness), use, nowSeconds)
    if (usedUp) return dim(usedUp)
    const here = instances
      .filter(instance => instance.machine_id === machine.id && instance.harness_type === harness)
      .sort((a, b) => a.name.localeCompare(b.name))
    const enabled = here.find(instance => instance.enabled)
    if (enabled) return { harness, start: { kind: 'instance', instanceId: enabled.id }, whyNot: null, use }
    if (here.length > 0) return dim(`${here[0].name} is switched off`)
    if (machineHarnesses === null) return dim(`${machine.name} has no ${labelOf(harness)} instance`)
    return { harness, start: { kind: 'find-or-create-instance' }, whyNot: null, use }
  })
}

/** Every harness with an enabled instance somewhere on the server, in the
 *  registry's order, then any the registry does not list, by id. The harness
 *  pane lists these for a machine, and for first-message placement, where the
 *  server picks the machine. */
export function harnessesInUse(instances: readonly Instance[], harnesses: readonly HarnessInfo[]): string[] {
  const inUse = new Set(instances.filter(instance => instance.enabled).map(instance => instance.harness_type as string))
  const registryOrder = harnesses.map(info => info.name).filter(name => inUse.has(name))
  const unlisted = [...inUse].filter(name => !registryOrder.includes(name)).sort()
  return [...registryOrder, ...unlisted]
}

// ── A server whose machines cannot be read ──────────────────────────────────

export interface NewSessionHarnessGroup {
  harness: string
  /** From the server's own harness registry. A harness the registry does not
   *  list cannot be reached there, so it is unavailable, never assumed on. */
  available: boolean
  instances: Instance[]
}

/** One server's enabled instances, grouped by harness and ordered by harness
 *  name. What the menu lists in place of the panes for a caller the machine
 *  registry is not open to: a person held to their grants is told the
 *  instances they may start on, and nothing about the machines behind them. */
export function newSessionHarnessGroups(
  instances: readonly Instance[],
  harnessMap: ReadonlyMap<string, HarnessInfo>,
): NewSessionHarnessGroup[] {
  const byHarness = new Map<string, Instance[]>()
  for (const instance of instances) {
    if (!instance.enabled) continue
    const list = byHarness.get(instance.harness_type) ?? []
    list.push(instance)
    byHarness.set(instance.harness_type, list)
  }
  return [...byHarness.entries()]
    .map(([harness, list]) => ({ harness, available: harnessMap.get(harness)?.available ?? false, instances: list }))
    .sort((a, b) => a.harness.localeCompare(b.harness))
}

// ── Recent ──────────────────────────────────────────────────────────────────

/** How many earlier targets the menu offers above the panes. */
export const RECENT_TARGETS_IN_NEW_SESSION_MENU = 2

/** The targets used before the one the New button holds, newest first: the
 *  recent instances that still exist and are enabled, without the button's
 *  own. */
export function recentNewSessionInstances(
  recentInstanceIds: readonly string[] | undefined,
  buttonInstanceId: string | undefined,
  instanceMap: ReadonlyMap<string, Instance>,
): Instance[] {
  const recent: Instance[] = []
  for (const id of recentInstanceIds ?? []) {
    if (id === buttonInstanceId) continue
    const instance = instanceMap.get(id)
    if (!instance?.enabled || recent.includes(instance)) continue
    recent.push(instance)
    if (recent.length === RECENT_TARGETS_IN_NEW_SESSION_MENU) break
  }
  return recent
}

/** Why a session cannot be started on this instance's machine now, or null:
 *  its runner is not connected. */
export function whyInstanceCannotStart(
  instance: Pick<Instance, 'machine_id'>,
  machineName: string,
  machineHarnesses: readonly MachineHarnesses[] | null,
): string | null {
  const state = machineHarnesses?.find(entry => entry.machine_id === instance.machine_id)
  return state?.runner_connected === false ? `${machineName} is not connected` : null
}

// ── Keys ────────────────────────────────────────────────────────────────────

/** The row the arrow keys move to, here and in the handoff picker: the next or
 *  previous one, wrapping, or the first or last for Home and End. -1 when
 *  there is none. */
export function nextRunTargetRowIndex(current: number, count: number, key: string): number {
  if (count === 0) return -1
  switch (key) {
    case 'ArrowDown': return current < 0 ? 0 : (current + 1) % count
    case 'ArrowUp': return current < 0 ? count - 1 : (current - 1 + count) % count
    case 'Home': return 0
    case 'End': return count - 1
    default: return current
  }
}

/** Whether two scopes name the same servers: which folder's menu is open. */
export function sameMenuScope(a: NewSessionMenuScope, b: NewSessionMenuScope): boolean {
  if (a.kind !== b.kind) return false
  return a.kind !== 'connected-server' || a.connectionId === (b as { connectionId: string }).connectionId
}

/** Marks a button that opens and closes the menu. A press on it is not "outside
 *  the menu": closing there and then toggling on the click would open the menu
 *  again instead of closing it. */
export const NEW_SESSION_MENU_TOGGLE_ATTRIBUTE = 'data-new-session-menu-toggle'
