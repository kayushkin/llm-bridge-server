import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import type { HarnessInfo, Instance, Machine, MachineHarnesses } from '@kayushkin/llm-bridge-types'
import { BridgeContext, type BridgeConfig } from '../src/context'
import { InstancesWithoutMachines } from '../src/components/chat/NewSessionMenu'
import {
  defaultNewSessionMachineId,
  harnessesInUse,
  newSessionHarnessGroups,
  newSessionHarnessRows,
  newSessionMachineRows,
  newSessionMenuServers,
  nextRunTargetRowIndex,
  recentNewSessionInstances,
  sameMenuScope,
  whyInstanceCannotStart,
} from '../src/newSessionMenu'
import { peerConnectionBridgeConfig } from '../src/peers'
import type { ConnectedServerListing } from '../src/serverListings'
import { harnessesPoll, harnessMapOf } from '../src/useBridgeHarnesses'
import { instancesPoll } from '../src/useBridgeInstances'
import { machinesPoll } from '../src/useBridgeMachines'

const instance = (overrides: Partial<Instance>): Instance => ({
  id: 'inst-1',
  harness_type: 'claude_code',
  name: 'CC',
  machine_id: 'm-1',
  max_concurrent_sessions: 1,
  enabled: true,
  created_at: '2026-10-28T00:00:00Z',
  updated_at: '2026-10-28T00:00:00Z',
  ...overrides,
} as Instance)

const harness = (name: string, available: boolean): HarnessInfo =>
  ({ name, label: name, emoji: '', available, capabilities: [] } as HarnessInfo)

const machine = (id: string, name: string, overrides: Partial<Machine> = {}): Machine =>
  ({ id, name, transport: 'runner', computer_use_allowed: false, created_at: '', updated_at: '', ...overrides } as Machine)

const machineHas = (machineId: string, harnesses: string[], overrides: Partial<MachineHarnesses> = {}): MachineHarnesses =>
  ({ machine_id: machineId, harnesses_known: true, harnesses, ...overrides } as MachineHarnesses)

const folder = (connectionId: string, label: string, blockedReason: string | null = null): ConnectedServerListing => ({
  connectionId,
  label,
  labelFromServer: true,
  blockedReason,
  blockedWord: blockedReason ? 'offline' : null,
})

describe('the servers the New session menu lists', () => {
  const folders = [folder('peer_connection_000001', 'laptop'), folder('peer_connection_000002', 'desk', 'desk is not connected now.')]

  it('puts this server first under its own name, then every connected server in the sidebar order', () => {
    const servers = newSessionMenuServers('main', folders, { kind: 'all' })
    expect(servers.map(s => s.label)).toEqual(['main', 'laptop', 'desk'])
    expect(servers[0].connectionId).toBeNull()
    expect(newSessionMenuServers(null, [], { kind: 'all' }).map(s => s.label)).toEqual(['This server'])
  })

  it('keeps a server that cannot be read, with its reason, so it does not vanish while offline', () => {
    const desk = newSessionMenuServers('main', folders, { kind: 'all' }).find(s => s.label === 'desk')
    expect(desk?.blockedReason).toBe('desk is not connected now.')
  })

  it("shows only the server whose folder's + opened it", () => {
    expect(newSessionMenuServers('main', folders, { kind: 'this-server' }).map(s => s.label)).toEqual(['main'])
    expect(newSessionMenuServers('main', folders, { kind: 'connected-server', connectionId: 'peer_connection_000001' }).map(s => s.label)).toEqual(['laptop'])
    expect(newSessionMenuServers('main', folders, { kind: 'connected-server', connectionId: 'gone' })).toEqual([])
  })

  it('tells one folder scope from another', () => {
    expect(sameMenuScope({ kind: 'this-server' }, { kind: 'this-server' })).toBe(true)
    expect(sameMenuScope({ kind: 'connected-server', connectionId: 'a' }, { kind: 'connected-server', connectionId: 'b' })).toBe(false)
    expect(sameMenuScope({ kind: 'all' }, { kind: 'this-server' })).toBe(false)
  })
})

describe("one server's machines", () => {
  const machines = [machine('m_server', 'server', { transport: 'local', emoji: '☁️' }), machine('m_laptop', 'laptop'), machine('m_desktop', 'desktop')]
  const has = [
    machineHas('m_server', ['claude_code', 'codex']),
    machineHas('m_laptop', ['codex'], { runner_connected: true }),
    machineHas('m_desktop', [], { runner_connected: false, harnesses_known: false }),
  ]

  it('lists them in the registry order, with the picture kind, and marks one whose runner is not connected as off', () => {
    const rows = newSessionMachineRows(machines, has, new Map([['m_laptop', 'laptop']]))
    expect(rows).toEqual([
      { machineId: 'm_server', name: 'server', emoji: '☁️', kind: null, off: false },
      { machineId: 'm_laptop', name: 'laptop', emoji: null, kind: 'laptop', off: false },
      { machineId: 'm_desktop', name: 'desktop', emoji: null, kind: null, off: true },
    ])
  })

  it('calls no machine off when the server did not say what machines have', () => {
    expect(newSessionMachineRows(machines, null, new Map()).map(row => row.off)).toEqual([false, false, false])
  })

  it("opens on the machine of the New button's target, or the first that can start something", () => {
    const rows = newSessionMachineRows(machines, has, new Map())
    expect(defaultNewSessionMachineId(rows, { machine_id: 'm_laptop' })).toBe('m_laptop')
    expect(defaultNewSessionMachineId(rows, undefined)).toBe('m_server')
    // The button's machine is off, and a machine of another server is not here.
    expect(defaultNewSessionMachineId(rows, { machine_id: 'm_desktop' })).toBe('m_server')
    expect(defaultNewSessionMachineId(rows, { machine_id: 'm_elsewhere' })).toBe('m_server')
    expect(defaultNewSessionMachineId(rows.filter(row => row.off), undefined)).toBeNull()
  })
})

describe('the harnesses offered on one machine', () => {
  const registry = [harness('claude_code', true), harness('codex', true), harness('inber', true), harness('goose', true)]
  const instances = [
    instance({ id: 'server-cc', harness_type: 'claude_code', name: 'server/claude_code', machine_id: 'm_server' }),
    instance({ id: 'server-codex-b', harness_type: 'codex', name: 'server/codex-b', machine_id: 'm_server' }),
    instance({ id: 'server-codex-a', harness_type: 'codex', name: 'server/codex-a', machine_id: 'm_server' }),
    instance({ id: 'server-inber', harness_type: 'inber', name: 'server/inber', machine_id: 'm_server' }),
    instance({ id: 'laptop-inber-off', harness_type: 'inber', name: 'laptop/inber', machine_id: 'm_laptop', enabled: false }),
    instance({ id: 'laptop-unlisted', harness_type: 'zz_unlisted', name: 'laptop/zz', machine_id: 'm_laptop' }),
  ]
  const has = [
    machineHas('m_server', ['claude_code', 'codex', 'inber', 'goose']),
    machineHas('m_laptop', ['claude_code', 'inber', 'zz_unlisted'], { runner_connected: true }),
    machineHas('m_desktop', [], { runner_connected: false, harnesses_known: false }),
    machineHas('m_remote', [], { harnesses_known: false }),
  ]
  const rowsOn = (id: string, name: string, machineHarnesses: MachineHarnesses[] | null = has) =>
    newSessionHarnessRows({ machine: { id, name }, instances, harnesses: registry, machineHarnesses, limits: null, nowSeconds: 0 })

  it('lists every harness with an enabled instance on the server, in the registry order, one the registry lacks last', () => {
    // goose is in the registry and on the server machine, but nothing uses it.
    expect(rowsOn('m_server', 'server').map(row => row.harness)).toEqual(['claude_code', 'codex', 'inber', 'zz_unlisted'])
  })

  it('offers the same harnesses for first-message placement, where the server picks the machine', () => {
    expect(harnessesInUse(instances, registry)).toEqual(['claude_code', 'codex', 'inber', 'zz_unlisted'])
    // A harness whose only instance is switched off is not offered.
    expect(harnessesInUse([instance({ harness_type: 'goose', enabled: false })], registry)).toEqual([])
  })

  it("starts on the machine's enabled instance, the first by name", () => {
    const rows = rowsOn('m_server', 'server')
    expect(rows[0].start).toEqual({ kind: 'instance', instanceId: 'server-cc' })
    expect(rows[1].start).toEqual({ kind: 'instance', instanceId: 'server-codex-a' })
  })

  it('asks the server for the instance when the machine has the harness and no instance', () => {
    const claudeCode = rowsOn('m_laptop', 'laptop')[0]
    expect(claudeCode).toEqual({ harness: 'claude_code', start: { kind: 'find-or-create-instance' }, whyNot: null, use: null })
  })

  it('dims a harness the machine does not have, and one whose only instance is switched off', () => {
    const rows = rowsOn('m_laptop', 'laptop')
    expect(rows.find(row => row.harness === 'codex')).toEqual({ harness: 'codex', start: null, whyNot: 'laptop does not have codex', use: null })
    expect(rows.find(row => row.harness === 'inber')).toEqual({ harness: 'inber', start: null, whyNot: 'laptop/inber is switched off', use: null })
    expect(rowsOn('m_server', 'server').find(row => row.harness === 'zz_unlisted')?.whyNot).toBe('server does not have zz_unlisted')
  })

  it('dims every harness on a machine whose runner is not connected', () => {
    expect(rowsOn('m_desktop', 'desktop').map(row => [row.start, row.whyNot])).toEqual(Array(4).fill([null, 'desktop is not connected']))
  })

  it('asks the server for the instance on a machine nothing can ask what it has', () => {
    expect(rowsOn('m_remote', 'remote').every(row => row.start?.kind === 'find-or-create-instance')).toBe(true)
  })

  it('offers only the instances that are there when the server did not say what machines have', () => {
    // A server built before GET /machines/harnesses has no route to make an instance either.
    const rows = rowsOn('m_laptop', 'laptop', null)
    expect(rows.find(row => row.harness === 'zz_unlisted')?.start).toEqual({ kind: 'instance', instanceId: 'laptop-unlisted' })
    expect(rows.find(row => row.harness === 'claude_code')).toEqual({ harness: 'claude_code', start: null, whyNot: 'laptop has no claude_code instance', use: null })
  })
})

describe('the recent targets', () => {
  const instanceMap = new Map([
    ['a', instance({ id: 'a' })],
    ['b', instance({ id: 'b' })],
    ['c', instance({ id: 'c', enabled: false })],
    ['d', instance({ id: 'd' })],
    ['e', instance({ id: 'e', machine_id: 'm_desktop' })],
  ])

  it("are the two used before the New button's own, skipping one that is gone or switched off", () => {
    expect(recentNewSessionInstances(['a', 'gone', 'c', 'b', 'd'], 'a', instanceMap).map(i => i.id)).toEqual(['b', 'd'])
    expect(recentNewSessionInstances(['a', 'b'], 'a', instanceMap).map(i => i.id)).toEqual(['b'])
    expect(recentNewSessionInstances(undefined, 'a', instanceMap)).toEqual([])
  })

  it("do not repeat the button's target even when it is not the newest", () => {
    // The button falls back to another instance when the newest is switched off.
    expect(recentNewSessionInstances(['c', 'b', 'a'], 'b', instanceMap).map(i => i.id)).toEqual(['a'])
  })

  it('are dimmed while their machine is not connected', () => {
    const has = [machineHas('m_desktop', [], { runner_connected: false, harnesses_known: false }), machineHas('m-1', ['claude_code'])]
    expect(whyInstanceCannotStart(instanceMap.get('e') as Instance, 'desktop', has)).toBe('desktop is not connected')
    expect(whyInstanceCannotStart(instanceMap.get('a') as Instance, 'server', has)).toBeNull()
    expect(whyInstanceCannotStart(instanceMap.get('e') as Instance, 'desktop', null)).toBeNull()
  })
})

describe("a server whose machines the caller may not read", () => {
  it('groups enabled instances by harness, ordered by name, with availability from that registry', () => {
    const groups = newSessionHarnessGroups(
      [
        instance({ id: 'a', harness_type: 'codex', name: 'Codex' }),
        instance({ id: 'b', harness_type: 'claude_code', name: 'CC' }),
        instance({ id: 'c', harness_type: 'claude_code', name: 'Off', enabled: false }),
        instance({ id: 'd', harness_type: 'aider', name: 'Aider' }),
      ],
      harnessMapOf([harness('codex', true), harness('claude_code', false)]),
    )
    expect(groups.map(g => [g.harness, g.available, g.instances.map(i => i.id)])).toEqual([
      ['aider', false, ['d']],
      ['claude_code', false, ['b']],
      ['codex', true, ['a']],
    ])
  })

  it('lists the instances by name with the harness logo, and disables one whose harness is down', async () => {
    const answers: Record<string, unknown> = {
      '/api/held/instances': [
        instance({ id: 'cc', name: 'Shared CC' }),
        instance({ id: 'codex', harness_type: 'codex', name: 'Shared Codex' }),
      ],
      '/api/held/harnesses': [
        { ...harness('claude_code', false), label: 'Claude Code', image: '/images/harnesses/claude_code.png' },
        { ...harness('codex', true), label: 'Codex', tint: '#10a37f' },
      ],
    }
    const fetchFn = (async (url: string) => {
      const body = answers[url]
      return body === undefined ? new Response('forbidden', { status: 403 }) : new Response(JSON.stringify(body), { status: 200 })
    }) as unknown as BridgeConfig['fetch']
    const config = { fetch: fetchFn, basePath: '/api/held', routes: {} } as unknown as BridgeConfig
    await instancesPoll(fetchFn, config.basePath).refresh()
    await harnessesPoll(fetchFn, config.basePath).refresh()

    const html = renderToStaticMarkup(
      createElement(BridgeContext.Provider, { value: config }, createElement(InstancesWithoutMachines, { onPick: () => {} })),
    )
    const buttons = html.split('<button').slice(1).map(part => part.slice(0, part.indexOf('</button>')))
    const claudeCode = buttons.find(b => b.includes('>Shared CC<')) ?? ''
    const codex = buttons.find(b => b.includes('>Shared Codex<')) ?? ''
    expect(claudeCode).toContain('aria-disabled="true"')
    expect(claudeCode).toContain('data-tooltip="claude_code harness unavailable"')
    expect(claudeCode).toContain('src="/api/held/images/harnesses/claude_code.png"')
    expect(codex).not.toContain('disabled')
    // No image in the registry: the first letter on the harness's tint.
    expect(codex).toMatch(/bc-run-target-logo-initial[^>]*background:#10a37f[^>]*>C</)
  })
})

describe('arrow keys', () => {
  it('move through the items, wrapping, and jump with Home and End', () => {
    expect(nextRunTargetRowIndex(-1, 3, 'ArrowDown')).toBe(0)
    expect(nextRunTargetRowIndex(2, 3, 'ArrowDown')).toBe(0)
    expect(nextRunTargetRowIndex(0, 3, 'ArrowUp')).toBe(2)
    expect(nextRunTargetRowIndex(-1, 3, 'ArrowUp')).toBe(2)
    expect(nextRunTargetRowIndex(1, 3, 'Home')).toBe(0)
    expect(nextRunTargetRowIndex(1, 3, 'End')).toBe(2)
    expect(nextRunTargetRowIndex(-1, 0, 'ArrowDown')).toBe(-1)
  })
})
