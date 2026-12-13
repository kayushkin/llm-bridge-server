import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { useSessionActions } from '@kayushkin/chat-core'
import type { HarnessInfo, Instance } from '@kayushkin/llm-bridge-types'
import { useBridgeConfig } from '../../context'
import { machineKind, type MachineKind } from '../../machineStats'
import { useBridgeHarnesses } from '../../useBridgeHarnesses'
import { useBridgeInstances } from '../../useBridgeInstances'
import { useBridgeMachines } from '../../useBridgeMachines'
import { useBridgePrefs } from '../../useBridgePrefs'
import { useMachineHarnesses } from '../../useMachineHarnesses'
import { useMachineStatsOverview } from '../../useMachineStats'
import { useMarkSubscriptionLimitsWatched, useSubscriptionLimits } from '../../useSubscriptionLimits'
import {
  harnessSubscriptionUse,
  subscriptionUseDescription,
  subscriptionUseLevel,
  subscriptionUseShortText,
  whySubscriptionIsUsedUp,
  type HarnessSubscriptionUse,
} from '../../subscriptionLimits'
import { tooltip } from '../../tooltip'
import {
  NEW_SESSION_MENU_TOGGLE_ATTRIBUTE,
  defaultNewSessionMachineId,
  harnessesInUse,
  newSessionHarnessGroups,
  newSessionHarnessRows,
  newSessionMachineRows,
  newSessionMenuServers,
  nextMenuItemIndex,
  recentNewSessionInstances,
  whyInstanceCannotStart,
  type NewSessionHarnessRow,
  type NewSessionMenuScope,
  type NewSessionMenuServer,
} from '../../newSessionMenu'
import { OnConnectedServer, useOptionalConnectedServers } from './ConnectedServers'
import { useNewSessionTarget } from './useNewSessionTarget'

/** A pick of an instance: the session starts there, on its harness. */
type InstancePick = { instanceId: string; harness: string }
/** A pick: an instance, or a harness whose machine the first message chooses. */
export type NewSessionPick = InstancePick | { placeByFirstMessage: true; harness: string }

interface NewSessionMenuProps {
  /** Which servers to list: all of them, or the one whose folder's + opened it. */
  scope?: NewSessionMenuScope
  /** A pick on THIS server, with the picked instance and its harness. The
   *  caller merges that harness's saved defaults and starts it. */
  onPick: (pick: NewSessionPick) => void
  /** A session was just started on a connected server (its store now holds the
   *  pending session); show it where the thread is. */
  onStartedOnConnectedServer?: (connectionId: string) => void
  onClose: () => void
}

/** A machine is a radio item (one is picked), a harness or a recent target a
 *  plain item (a press starts the session). A dimmed row is `aria-disabled`,
 *  not `disabled`: the arrow keys pass it and a press does nothing, but
 *  resting the pointer on it still says why (`dimmed`). */
const MENU_ITEM_SELECTOR = 'button[role^="menuitem"]:not(:disabled):not([aria-disabled="true"])'
/** The props of a row nothing can start from now. */
function dimmed(isDimmed: boolean) {
  return isDimmed ? { 'aria-disabled': true, 'data-dimmed': '' } : {}
}

const MACHINE_PANE = 'machines'
const HARNESS_PANE = 'harnesses'

/** Which machine is picked: the server it belongs to, and its id there. Machine
 *  ids are each server's own, so the id alone does not name a machine. Or, on
 *  this server, no machine: the first message chooses it. */
type MachineSelection =
  | { serverKey: string; machineId: string }
  | { serverKey: string; firstMessage: true }

/** The New session menu.
 *
 *  Under "Recent": the two targets used before the one the New button holds.
 *  Then two panes. Left, every machine under the name of its server: this one
 *  first, then each server it is connected to. Right, the harnesses. A press on
 *  a machine picks it; a press on a harness starts the session on the picked
 *  machine. The menu opens on the machine of the New button's own target. A
 *  harness the picked machine does not have is dimmed, and so is a machine
 *  whose runner is not connected, marked "off". Above this server's machines,
 *  Auto leaves the machine to the chat's first message (`place_by_first_message`
 *  on the create); a harness pressed under it starts that way, and the New
 *  button keeps the choice until an instance is picked.
 *
 *  A connected server's instances, machines, harness registry and saved
 *  defaults are read under its own store and config (`OnConnectedServer`),
 *  through this server's proxy for the connection, never from this host's. A
 *  server that cannot be read stays listed with the reason and offers nothing.
 *
 *  A caller the machine registry is not open to (a person held to their
 *  grants) gets no panes: the instances they may start on, by name.
 *
 *  Up and Down move through the items, Home and End jump, Right goes from a
 *  machine to the harnesses and Left back, Enter presses, Escape closes. */
export default function NewSessionMenu({ scope = { kind: 'all' }, onPick, onStartedOnConnectedServer, onClose }: NewSessionMenuProps) {
  const connected = useOptionalConnectedServers()
  const menuRef = useRef<HTMLDivElement>(null)
  const [selection, setSelection] = useState<MachineSelection | null>(null)
  // Read under this server's own config: the menu is mounted there.
  const thisServerTarget = useNewSessionTarget()
  // The harness rows show how much of each subscription is used; ask
  // usage-store for a fresh reading while the menu is open.
  useMarkSubscriptionLimitsWatched()

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      const target = e.target as Element | null
      if (target?.closest?.(`[${NEW_SESSION_MENU_TOGGLE_ATTRIBUTE}]`)) return
      if (menuRef.current && !menuRef.current.contains(target as Node)) onClose()
    }
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [onClose])

  // Focus the menu itself when it opens, so the arrow keys reach it before any
  // server's machines have loaded.
  useEffect(() => {
    menuRef.current?.focus()
  }, [])

  const onKeyDown = useCallback((event: KeyboardEvent<HTMLDivElement>) => {
    const menu = menuRef.current
    if (!menu) return
    const focused = document.activeElement as HTMLElement | null
    if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
      const from = event.key === 'ArrowRight' ? MACHINE_PANE : HARNESS_PANE
      const to = event.key === 'ArrowRight' ? HARNESS_PANE : MACHINE_PANE
      if (!focused?.closest(`[data-pane="${from}"]`)) return
      const pane = menu.querySelector(`[data-pane="${to}"]`)
      const next = pane?.querySelector<HTMLButtonElement>('button[aria-checked="true"]')
        ?? pane?.querySelector<HTMLButtonElement>(MENU_ITEM_SELECTOR)
      if (!next) return
      event.preventDefault()
      next.focus()
      return
    }
    if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
    const items = Array.from(menu.querySelectorAll<HTMLButtonElement>(MENU_ITEM_SELECTOR))
    const next = nextMenuItemIndex(items.findIndex(item => item === focused), items.length, event.key)
    if (next < 0) return
    event.preventDefault()
    items[next].focus()
  }, [])

  const servers = useMemo(
    () => newSessionMenuServers(connected?.thisServerName ?? null, connected?.servers ?? [], scope),
    [connected?.thisServerName, connected?.servers, scope],
  )

  // Read under this server's own config: the menu is mounted there.
  const thisServerMachines = useBridgeMachines()
  const thisServerListed = servers.some(server => server.connectionId === null)
  const thisServerHasNoMachineList = thisServerListed && !thisServerMachines.loading && thisServerMachines.machines.length === 0

  const blockedReasonOf = (server: NewSessionMenuServer): string | null => {
    if (server.connectionId === null) return null
    return server.blockedReason ?? (connected?.storeOf(server.connectionId) ? null : `Connecting to ${server.label}…`)
  }
  const paneServers = servers.filter(server => !(server.connectionId === null && thisServerHasNoMachineList))
  const readableServers = paneServers.filter(server => blockedReasonOf(server) === null)
  // The server whose machine is picked. Before a pick, and when the picked
  // machine's server has gone, the first server that can be read.
  const selectedServer = readableServers.find(server => server.key === selection?.serverKey) ?? readableServers[0] ?? null
  // First-message placement is this server's alone. Before a pick, the menu
  // opens on it when the New button holds it.
  const firstMessagePicked = selectedServer?.connectionId === null
    && (selection ? 'firstMessage' in selection : thisServerTarget.opts?.placeByFirstMessage === true)
  const selectedMachineId = selection && 'machineId' in selection && selection.serverKey === selectedServer?.key
    ? selection.machineId
    : null

  const pickOnThisServer = (pick: NewSessionPick) => { onPick(pick); onClose() }

  return (
    <div className="bc-new-session-menu" role="menu" ref={menuRef} tabIndex={-1} onKeyDown={onKeyDown}>
      {servers.length === 0 && <div className="bc-new-session-empty">That server is no longer connected.</div>}
      {thisServerListed && <RecentTargets onPick={pickOnThisServer} />}
      {thisServerHasNoMachineList && <InstancesWithoutMachines onPick={pickOnThisServer} />}
      {paneServers.length > 0 && (
        <div className="bc-new-session-panes">
          <div className="bc-new-session-pane" data-pane={MACHINE_PANE}>
            {paneServers.map(server => {
              const blocked = blockedReasonOf(server)
              return (
                <div key={server.key} className={`bc-new-session-server${blocked ? ' bc-new-session-server-blocked' : ''}`} data-server={server.key}>
                  <div className="bc-new-session-section" {...tooltip(blocked)}>{server.label}</div>
                  {blocked ? <div className="bc-new-session-note">{blocked}</div> : (
                    <OnServer server={server}>
                      {server.connectionId === null && (
                        <FirstMessagePlacementRow
                          checked={firstMessagePicked}
                          onSelect={() => setSelection({ serverKey: server.key, firstMessage: true })}
                        />
                      )}
                      <MachineRows
                        selectedMachineId={server.key === selectedServer?.key && !firstMessagePicked ? selectedMachineId : undefined}
                        onSelect={machineId => setSelection({ serverKey: server.key, machineId })}
                      />
                    </OnServer>
                  )}
                </div>
              )
            })}
          </div>
          <div className="bc-new-session-pane" data-pane={HARNESS_PANE}>
            <div className="bc-new-session-section">Harness</div>
            {selectedServer === null ? <div className="bc-new-session-note">No server to start on.</div> : (
              <OnServer server={selectedServer}>
                {firstMessagePicked ? (
                  <FirstMessagePlacementHarnessRows onPick={pickOnThisServer} />
                ) : selectedServer.connectionId === null ? (
                  <HarnessRows key={selectedServer.key} machineId={selectedMachineId} onPick={pickOnThisServer} />
                ) : (
                  <ConnectedServerHarnessRows
                    key={selectedServer.key}
                    machineId={selectedMachineId}
                    onStarted={() => { onStartedOnConnectedServer?.(selectedServer.connectionId as string); onClose() }}
                  />
                )}
              </OnServer>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

/** Runs `children` under the server's own store and config: as they are for
 *  this server, through the connection's proxy for a connected one. */
function OnServer({ server, children }: { server: NewSessionMenuServer; children: ReactNode }) {
  if (server.connectionId === null) return <>{children}</>
  return <OnConnectedServer connectionId={server.connectionId}>{children}</OnConnectedServer>
}

/** What the menu reads about whichever server's config it is rendered under.
 *  The machine pane and the harness pane both call it, so they agree on which
 *  machine the menu opens on; every read behind it is a shared poll, so two
 *  callers cost one request each. */
function useNewSessionServerChoices() {
  const config = useBridgeConfig()
  const { instances, instanceMap, loading: instancesLoading, error: instancesError } = useBridgeInstances()
  const { machines, loading: machinesLoading, error: machinesError } = useBridgeMachines()
  const { harnesses, harnessMap, basePath } = useBridgeHarnesses()
  const { machineHarnesses, findOrCreateInstance } = useMachineHarnesses()
  const stats = useMachineStatsOverview(config)
  const target = useNewSessionTarget()

  const kindOfMachine = useMemo(() => {
    const kinds = new Map<string, MachineKind>()
    if (stats.data?.state !== 'reported') return kinds
    for (const overview of stats.data.value) {
      const kind = machineKind(overview.latest)
      if (kind) kinds.set(overview.machine.id, kind)
    }
    return kinds
  }, [stats.data])
  const machineRows = useMemo(
    () => newSessionMachineRows(machines, machineHarnesses, kindOfMachine),
    [machines, machineHarnesses, kindOfMachine],
  )
  const lastInstance = target.opts?.instanceId ? instanceMap.get(target.opts.instanceId) : undefined
  const defaultMachineId = useMemo(() => defaultNewSessionMachineId(machineRows, lastInstance), [machineRows, lastInstance])

  return {
    instances, instanceMap, instancesLoading, instancesError,
    machines, machinesLoading, machinesError, machineRows, defaultMachineId, kindOfMachine,
    harnesses, harnessMap, basePath,
    machineHarnesses, findOrCreateInstance,
    target,
  }
}

/** One server's machines. `selectedMachineId` is the picked machine's id when
 *  it is one of this server's, null when this server is the picked one and no
 *  machine was pressed yet (the default is then shown as picked), and undefined
 *  when another server's machine, or Auto, is picked. */
function MachineRows({ selectedMachineId, onSelect }: {
  selectedMachineId: string | null | undefined
  onSelect: (machineId: string) => void
}) {
  const { machineRows, machinesLoading, machinesError, defaultMachineId } = useNewSessionServerChoices()
  if (machineRows.length === 0) {
    if (machinesError) return <div className="bc-new-session-note">Could not read its machines: {machinesError}</div>
    return <div className="bc-new-session-note">{machinesLoading ? 'Reading its machines…' : 'No machines.'}</div>
  }
  const shownAsSelected = selectedMachineId === undefined ? null : selectedMachineId ?? defaultMachineId
  return (
    <>
      {machineRows.map(row => (
        <button
          key={row.machineId}
          type="button"
          role="menuitemradio"
          aria-checked={row.machineId === shownAsSelected}
          className="bc-new-session-row bc-new-session-machine"
          {...dimmed(row.off)}
          {...tooltip(row.off ? `${row.name} is not connected` : null)}
          onClick={() => { if (!row.off) onSelect(row.machineId) }}
        >
          <MachinePicture kind={row.kind} emoji={row.emoji} />
          <span className="bc-new-session-row-name">{row.name}</span>
          {row.off && <span className="bc-new-session-row-tail">off</span>}
        </button>
      ))}
    </>
  )
}

const FIRST_MESSAGE_PLACEMENT_EXPLANATION =
  'This server reads the first message and starts the chat on the machine it needs: here for this server\'s repos, files and services, another machine for Rust or GPU work or anything else'

/** The machine-pane row that leaves the machine to the first message. */
function FirstMessagePlacementRow({ checked, onSelect }: { checked: boolean; onSelect: () => void }) {
  return (
    <button
      type="button"
      role="menuitemradio"
      aria-checked={checked}
      className="bc-new-session-row bc-new-session-machine bc-new-session-first-message"
      {...tooltip(FIRST_MESSAGE_PLACEMENT_EXPLANATION)}
      onClick={onSelect}
    >
      <MachinePicture kind={null} emoji="⇄" />
      <span className="bc-new-session-row-name">Auto</span>
      <span className="bc-new-session-row-tail">by first message</span>
    </button>
  )
}

/** The harnesses this server can place by first message: every one with an
 *  enabled instance, since the server picks the machine. */
function FirstMessagePlacementHarnessRows({ onPick }: { onPick: (pick: NewSessionPick) => void }) {
  const { instances, instancesLoading, instancesError, harnesses, harnessMap, basePath } = useNewSessionServerChoices()
  const { limits } = useSubscriptionLimits()
  const names = useMemo(() => harnessesInUse(instances, harnesses), [instances, harnesses])
  const nowSeconds = Date.now() / 1000
  if (names.length === 0) {
    if (instancesError) return <div className="bc-new-session-note">Could not read its instances: {instancesError}</div>
    return <div className="bc-new-session-note">{instancesLoading ? 'Reading…' : 'No harness is set up on this server.'}</div>
  }
  return (
    <>
      {names.map(harness => {
        const info = harnessMap.get(harness)
        const label = info?.label || harness
        const use = harnessSubscriptionUse(info, limits, nowSeconds)
        const whyNot = whySubscriptionIsUsedUp(label, use, nowSeconds)
        return (
          <button
            key={harness}
            type="button"
            role="menuitem"
            className="bc-new-session-row bc-new-session-harness"
            {...dimmed(whyNot !== null)}
            {...tooltip(withSubscriptionUse(whyNot ?? `Start ${label} on the machine its first message needs`, use, nowSeconds))}
            onClick={() => { if (whyNot === null) onPick({ placeByFirstMessage: true, harness }) }}
          >
            <HarnessLogo harness={harness} info={info} basePath={basePath} />
            <HarnessRowLabel label={label} use={use} />
            {whyNot === null && <span className="bc-new-session-row-tail bc-new-session-row-tail-start">start</span>}
          </button>
        )
      })}
    </>
  )
}

/** A connected server's harness rows. The session is started here, in that
 *  server's own store and with its own saved defaults, and its pick recorded
 *  in its own prefs. */
function ConnectedServerHarnessRows({ machineId, onStarted }: { machineId: string | null; onStarted: () => void }) {
  const target = useNewSessionTarget()
  const { newSession } = useSessionActions()
  return (
    <HarnessRows
      machineId={machineId}
      onPick={({ instanceId, harness }) => {
        target.remember(instanceId)
        newSession(target.optsFor(instanceId, harness))
        onStarted()
      }}
    />
  )
}

/** The harnesses of whichever server's config this is rendered under, for one
 *  of its machines: `machineId`, or the machine the menu opens on when none
 *  was pressed yet. A press starts on the machine's instance of that harness,
 *  asking the server for it first when the machine has none. */
function HarnessRows({ machineId, onPick }: { machineId: string | null; onPick: (pick: InstancePick) => void }) {
  const choices = useNewSessionServerChoices()
  const { machines, instances, harnesses, harnessMap, basePath, machineHarnesses, findOrCreateInstance } = choices
  const { limits, error: limitsError } = useSubscriptionLimits()
  const machine = machines.find(candidate => candidate.id === (machineId ?? choices.defaultMachineId))
  const [gettingInstanceFor, setGettingInstanceFor] = useState<string | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  // A refusal is about the machine it was asked of; it does not follow the
  // user to the next machine they pick.
  useEffect(() => { setProblem(null) }, [machine?.id])

  const rows = useMemo(
    () => (machine ? newSessionHarnessRows({ machine, instances, harnesses, machineHarnesses, limits, nowSeconds: Date.now() / 1000 }) : []),
    [machine, instances, harnesses, machineHarnesses, limits],
  )

  if (!machine) {
    if (choices.machinesLoading) return <div className="bc-new-session-note">Reading…</div>
    return <div className="bc-new-session-note">No machine here can start a session now.</div>
  }
  if (rows.length === 0) {
    if (choices.instancesError) return <div className="bc-new-session-note">Could not read its instances: {choices.instancesError}</div>
    return <div className="bc-new-session-note">{choices.instancesLoading ? 'Reading…' : 'No harness is set up on this server.'}</div>
  }

  const press = async (row: NewSessionHarnessRow) => {
    if (!row.start || gettingInstanceFor) return
    if (row.start.kind === 'instance') {
      onPick({ instanceId: row.start.instanceId, harness: row.harness })
      return
    }
    setGettingInstanceFor(row.harness)
    setProblem(null)
    try {
      const instance = await findOrCreateInstance(machine.id, row.harness)
      onPick({ instanceId: instance.id, harness: row.harness })
    } catch (error) {
      setProblem(error instanceof Error ? error.message : `${error}`)
      setGettingInstanceFor(null)
    }
  }

  return (
    <>
      {rows.map(row => {
        const info = harnessMap.get(row.harness)
        const label = info?.label || row.harness
        const getting = gettingInstanceFor === row.harness
        return (
          <button
            key={row.harness}
            type="button"
            role="menuitem"
            className="bc-new-session-row bc-new-session-harness"
            disabled={gettingInstanceFor !== null}
            {...dimmed(row.start === null)}
            data-getting-instance={getting ? '' : undefined}
            {...tooltip(withSubscriptionUse(row.whyNot ?? `Start ${label} on ${machine.name}`, row.use, Date.now() / 1000))}
            onClick={() => { void press(row) }}
          >
            <HarnessLogo harness={row.harness} info={info} basePath={basePath} />
            <HarnessRowLabel label={label} use={row.use} />
            {row.start !== null && <span className="bc-new-session-row-tail bc-new-session-row-tail-start">{getting ? '…' : 'start'}</span>}
          </button>
        )
      })}
      {problem && <div className="bc-new-session-problem" role="alert">{problem}</div>}
      {limitsError && <div className="bc-new-session-note">Could not read subscription limits: {limitsError}</div>}
    </>
  )
}

/** The targets used before the one the New button holds, newest first. Read
 *  from this server's prefs, so it lists this server's targets only: a session
 *  started on a connected server is recorded in that server's prefs. */
function RecentTargets({ onPick }: { onPick: (pick: InstancePick) => void }) {
  const { fetch: bridgeFetch, basePath: prefsBasePath } = useBridgeConfig()
  const { prefs } = useBridgePrefs({ fetch: bridgeFetch, endpoint: `${prefsBasePath}/bridge-prefs` })
  const { instanceMap, machines, harnessMap, basePath, machineHarnesses, kindOfMachine, target } = useNewSessionServerChoices()
  const { limits } = useSubscriptionLimits()
  const recent = useMemo(
    () => recentNewSessionInstances(prefs.recent_instance_ids, target.opts?.instanceId, instanceMap),
    [prefs.recent_instance_ids, target.opts?.instanceId, instanceMap],
  )
  if (recent.length === 0) return null
  return (
    <div className="bc-new-session-recent">
      <div className="bc-new-session-section">Recent</div>
      {recent.map(instance => {
        const info = harnessMap.get(instance.harness_type)
        const label = info?.label || instance.harness_type
        const machine = instance.machine ?? machines.find(candidate => candidate.id === instance.machine_id)
        const nowSeconds = Date.now() / 1000
        const use = harnessSubscriptionUse(info, limits, nowSeconds)
        const whyNot = (machine ? whyInstanceCannotStart(instance, machine.name, machineHarnesses) : null)
          ?? whySubscriptionIsUsedUp(label, use, nowSeconds)
        return (
          <button
            key={instance.id}
            type="button"
            role="menuitem"
            className="bc-new-session-row bc-new-session-recent-target"
            {...dimmed(whyNot !== null)}
            {...tooltip(withSubscriptionUse(whyNot ?? `New chat in ${instance.name}`, use, nowSeconds))}
            onClick={() => { if (whyNot === null) onPick({ instanceId: instance.id, harness: instance.harness_type }) }}
          >
            <HarnessLogo harness={instance.harness_type} info={info} basePath={basePath} />
            <span className="bc-new-session-row-name">{label}</span>
            {machine && (
              <>
                <span className="bc-new-session-row-on" aria-hidden>·</span>
                <MachinePicture kind={kindOfMachine.get(machine.id) ?? null} emoji={machine.emoji || null} />
                <span className="bc-new-session-row-machine">{machine.name}</span>
              </>
            )}
            <SubscriptionUseTail use={use} />
          </button>
        )
      })}
    </div>
  )
}

/** This server's enabled instances by name, for a caller its machine registry
 *  is not open to. Availability is per harness, from the server's registry, as
 *  it gates the row's `disabled`, its title and the press together. */
export function InstancesWithoutMachines({ onPick }: { onPick: (pick: InstancePick) => void }) {
  const { instances, loading, error } = useBridgeInstances()
  const { harnessMap, basePath, error: harnessError } = useBridgeHarnesses()
  const groups = useMemo(() => newSessionHarnessGroups(instances, harnessMap), [instances, harnessMap])

  if (error) return <div className="bc-new-session-empty">Could not read its instances: {error}</div>
  if (groups.length === 0) {
    return <div className="bc-new-session-empty">{loading ? 'Reading its instances…' : 'No instances configured.'}</div>
  }
  return (
    <div className="bc-new-session-instances">
      {harnessError && <div className="bc-new-session-note">Could not read its harnesses, so none is shown as available: {harnessError}</div>}
      {groups.flatMap(group => group.instances.map((instance: Instance) => (
        <button
          key={instance.id}
          type="button"
          role="menuitem"
          className="bc-new-session-row bc-new-session-instance"
          {...dimmed(!group.available)}
          {...tooltip(group.available ? `New chat in ${instance.name}` : `${group.harness} harness unavailable`)}
          onClick={() => { if (group.available) onPick({ instanceId: instance.id, harness: instance.harness_type }) }}
        >
          <HarnessLogo harness={group.harness} info={harnessMap.get(group.harness)} basePath={basePath} />
          <span className="bc-new-session-row-name">{instance.name}</span>
        </button>
      )))}
    </div>
  )
}

/** A harness's logo: its image from the server's registry, or, when it has
 *  none or the image will not load, the first letter of its name on its own
 *  tint. */
function HarnessLogo({ harness, info, basePath }: { harness: string; info: HarnessInfo | undefined; basePath: string }) {
  const [imageFailed, setImageFailed] = useState(false)
  if (info?.image && !imageFailed) {
    return <img className="bc-new-session-logo" src={`${basePath}${info.image}`} alt="" onError={() => setImageFailed(true)} />
  }
  const label = info?.label || harness
  return (
    <span className="bc-new-session-logo bc-new-session-logo-initial" style={info?.tint ? { background: info.tint } : undefined} aria-hidden>
      {label.slice(0, 1).toUpperCase()}
    </span>
  )
}

/** The share of the harness's subscription used, in its fullest window, at
 *  the row's end: `60%`, colored by how full it is (`data-level`), and `60%?`
 *  when the snapshot is stale. Nothing for a harness that bills none. */
function SubscriptionUseTail({ use }: { use: HarnessSubscriptionUse | null }) {
  if (!use) return null
  const text = subscriptionUseShortText(use)
  if (text === null) return null
  return (
    <span className="bc-new-session-row-tail bc-new-session-row-usage" data-level={subscriptionUseLevel(use) ?? undefined}>
      {text}
    </span>
  )
}

/** A harness row's name and its subscription share, kept together on the
 *  row's first line: the row wraps whatever does not fit onto a hidden second
 *  line, and in a menu as narrow as the sidebar the name alone would fill the
 *  first. Here the name gives way to the share instead, and "start" is what
 *  wraps. */
function HarnessRowLabel({ label, use }: { label: string; use: HarnessSubscriptionUse | null }) {
  return (
    <span className="bc-new-session-row-label">
      <span className="bc-new-session-row-name">{label}</span>
      <SubscriptionUseTail use={use} />
    </span>
  )
}

/** A row's hover label, with every window of its subscription after it. */
function withSubscriptionUse(label: string, use: HarnessSubscriptionUse | null, nowSeconds: number): string {
  return use ? `${label}. ${subscriptionUseDescription(use, nowSeconds)}` : label
}

/** A machine's picture. The zine skin paints its kind (`data-picture`, as on
 *  the Machines page); the other themes show the machine's own emoji, and a
 *  machine with neither keeps the empty slot so the names line up. */
function MachinePicture({ kind, emoji }: { kind: MachineKind | null; emoji: string | null }) {
  return <span className="bc-new-session-machine-picture" data-picture={kind ?? undefined} aria-hidden>{emoji}</span>
}
