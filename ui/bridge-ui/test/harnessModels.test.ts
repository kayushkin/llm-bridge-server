import { describe, expect, it } from 'vitest'
import {
  COMMON_EFFORT_LEVELS,
  effortLabel,
  effortLevelsFor,
  listedModelsOf,
  persistentModeSwitch,
  registryModelsFor,
  type ListedModel,
} from '../src/harnessModels'
import type { HarnessInfo } from '../src/types'

const model = (id: string, efforts: string[], supportsPersistent = false): ListedModel =>
  ({ id, name: id.toUpperCase(), efforts: efforts.map(value => ({ value })), supportsPersistent })

const listed = [
  model('astra', ['low', 'high', 'max', 'ultra'], true),
  model('terra', ['minimal', 'low', 'medium', 'high']),
  model('haiku', []),
]

const harness: HarnessInfo = {
  name: 'codex', label: 'Codex', emoji: '', available: true, binary: 'x', capabilities: ['model', 'effort'], pty: false, supported_providers: ['openai'],
} as unknown as HarnessInfo

describe('the effort levels to offer', () => {
  const values = (levels: readonly { value: string }[]) => levels.map(level => level.value)

  it('are the ones the model takes, and none for a model without the setting', () => {
    expect(values(effortLevelsFor(listed, 'astra'))).toEqual(['low', 'high', 'max', 'ultra'])
    expect(effortLevelsFor(listed, 'haiku')).toEqual([])
  })

  it('are every level some model takes, still lowest first, while the model is not known', () => {
    expect(values(effortLevelsFor(listed, ''))).toEqual(['minimal', 'low', 'medium', 'high', 'max', 'ultra'])
  })

  it('are the common ones for a harness that gives no list', () => {
    expect(effortLevelsFor(undefined, 'astra')).toBe(COMMON_EFFORT_LEVELS)
  })

  it('are named without a list of names, so a new one needs no change', () => {
    expect(['xhigh', 'ultra', 'low'].map(effortLabel)).toEqual(['XHigh', 'Ultra', 'Low'])
  })
})

describe('the persistent mode switch', () => {
  it('works on a model that has the mode and says which one does on another', () => {
    expect(persistentModeSwitch(listed, 'astra')).toEqual({ unavailableBecause: null })
    expect(persistentModeSwitch(listed, 'terra')).toEqual({ unavailableBecause: 'Only on ASTRA' })
    expect(persistentModeSwitch(listed, '')).toEqual({ unavailableBecause: 'Only on ASTRA' })
  })

  it('is not there where no model has it, or nobody knows', () => {
    expect(persistentModeSwitch([model('terra', ['low'])], 'terra')).toBeNull()
    expect(persistentModeSwitch(undefined, 'astra')).toBeNull()
  })
})

describe('the models a harness can be put on', () => {
  const registry = [{ id: 'gpt-old', provider: 'openai' }, { id: 'terra', provider: 'openai' }, { id: 'opus', provider: 'anthropic' }, { id: 'astra', provider: 'openai' }]

  it('are the ones its program lists, in its order', () => {
    const listing = { ...harness, model_list: { harness: 'codex', program_version: '1', models: [{ id: 'astra', name: 'Astra', supports_persistent: true }, { id: 'terra', name: 'Terra', efforts: [{ value: 'low' }] }] } } as HarnessInfo
    expect(registryModelsFor(listing, registry).map(({ id }) => id)).toEqual(['astra', 'terra'])
    expect(listedModelsOf(listing)).toEqual([
      { id: 'astra', name: 'Astra', efforts: [], supportsPersistent: true },
      { id: 'terra', name: 'Terra', efforts: [{ value: 'low' }], supportsPersistent: false },
    ])
  })

  it("are its providers' models when its program gives no list", () => {
    expect(registryModelsFor(harness, registry).map(({ id }) => id)).toEqual(['gpt-old', 'terra', 'astra'])
    expect(listedModelsOf(harness)).toBeUndefined()
  })
})
