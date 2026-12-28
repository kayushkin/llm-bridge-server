import { describe, expect, it } from 'vitest'
import {
  COMMON_EFFORT_LEVELS,
  effortLabel,
  effortLevelsFor,
  listedModelsOf,
  persistentModeSwitch,
  registryModelsFor,
  speedExplanation,
  speedPicker,
  type ListedModel,
} from '../src/harnessModels'
import type { HarnessInfo } from '../src/types'

const fast = { id: 'priority', name: 'Fast', description: '2x speed, increased usage', outsidePlan: false }
const model = (id: string, efforts: string[], supportsPersistent = false, serviceTiers = [] as ListedModel['serviceTiers']): ListedModel =>
  ({ id, name: id.toUpperCase(), efforts: efforts.map(value => ({ value })), supportsPersistent, serviceTiers })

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

describe('the speed picker', () => {
  const models = [model('astra', [], false, [fast]), model('sol', [], false, [fast]), model('terra', [], false, [fast]), model('haiku', [])]

  it('offers the speeds the model has, and says which models have one where it has none', () => {
    expect(speedPicker(models, 'astra')).toEqual({ tiers: [fast], unavailableBecause: null })
    expect(speedPicker(models, 'haiku')).toEqual({ tiers: [], unavailableBecause: 'Only on ASTRA, SOL and TERRA' })
  })

  it('is not there where no model has one, or nobody knows', () => {
    expect(speedPicker(listed, 'astra')).toBeNull()
    expect(speedPicker(undefined, 'astra')).toBeNull()
  })

  it('says what a speed does, and who pays when the plan does not', () => {
    expect(speedExplanation(fast)).toBe('2x speed, increased usage.')
    expect(speedExplanation({ ...fast, outsidePlan: true })).toMatch(/^2x speed, increased usage\. .*paid from usage credits\.$/)
    expect(speedExplanation({ id: 'x', name: 'X', outsidePlan: false })).toBe('')
  })
})

describe('the models a harness can be put on', () => {
  const registry = [{ id: 'gpt-old', provider: 'openai' }, { id: 'terra', provider: 'openai' }, { id: 'opus', provider: 'anthropic' }, { id: 'astra', provider: 'openai' }]

  it('are the ones its program lists, in its order', () => {
    const listing = { ...harness, model_list: { harness: 'codex', program_version: '1', models: [{ id: 'astra', name: 'Astra', supports_persistent: true, service_tiers: [{ id: 'fast', name: 'Fast', outside_plan: true }] }, { id: 'terra', name: 'Terra', efforts: [{ value: 'low' }] }] } } as HarnessInfo
    expect(registryModelsFor(listing, registry).map(({ id }) => id)).toEqual(['astra', 'terra'])
    expect(listedModelsOf(listing)).toEqual([
      { id: 'astra', name: 'Astra', efforts: [], supportsPersistent: true, serviceTiers: [{ id: 'fast', name: 'Fast', outsidePlan: true }] },
      { id: 'terra', name: 'Terra', efforts: [{ value: 'low' }], supportsPersistent: false, serviceTiers: [] },
    ])
  })

  it("are its providers' models when its program gives no list", () => {
    expect(registryModelsFor(harness, registry).map(({ id }) => id)).toEqual(['gpt-old', 'terra', 'astra'])
    expect(listedModelsOf(harness)).toBeUndefined()
  })
})
