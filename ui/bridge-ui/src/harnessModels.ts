// What a harness's models take: the pure rules behind the effort and speed pickers
// and the persistent mode switch. The harness's own program says it (`model_list` of
// `GET /harnesses`), and the server reads that again on a schedule, so a new model
// or a new level needs no change here. The server has the last word: it refuses
// what a model does not take, and fits the settings when the model changes.

import type { HarnessModel, HarnessModelEffort, HarnessModelServiceTier } from '@kayushkin/chat-core'
import type { HarnessInfo } from './types'

/** The reasoning-effort levels of a harness that does not say which ones its
 *  models take, lowest first. */
export const COMMON_EFFORT_LEVELS: readonly HarnessModelEffort[] = ['low', 'medium', 'high', 'xhigh', 'max'].map((value) => ({ value }))

/** What these rules read of a model a harness's program lists. The models of
 *  chat-core's `HarnessMeta.modelList` are such already, and `listedModelsOf`
 *  makes them from the `HarnessInfo` that `useBridgeHarnesses` answers. */
export type ListedModel = Pick<HarnessModel, 'id' | 'name' | 'efforts' | 'supportsPersistent' | 'serviceTiers'>

/** The models a harness's program lists; undefined when it gives no list. */
export function listedModelsOf(harness: HarnessInfo): ListedModel[] | undefined {
  return harness.model_list?.models.map(({ id, name, efforts, supports_persistent, service_tiers }) => ({
    id, name, efforts: efforts ?? [], supportsPersistent: supports_persistent ?? false,
    serviceTiers: (service_tiers ?? []).map((tier) => ({ id: tier.id, name: tier.name, description: tier.description, outsidePlan: tier.outside_plan ?? false })),
  }))
}

/** The registry's models a harness can be put on: the ones its program lists,
 *  in its order, or for a harness that gives no list, its providers' models.
 *  chat-core's `modelsForHarness` says the same of the models it holds. */
export function registryModelsFor<Model extends { id: string; provider: string }>(harness: HarnessInfo, registry: readonly Model[]): Model[] {
  if (harness.model_list) {
    return harness.model_list.models.flatMap(({ id }) => registry.find((model) => model.id === id) ?? [])
  }
  return registry.filter((model) => !harness.supported_providers?.length || harness.supported_providers.includes(model.provider))
}

/** The effort levels to offer for a model, lowest first: the ones the harness's
 *  own program says it takes, and none for a model with no effort setting. For
 *  a model the list does not hold, such as the harness's own choice before it
 *  is known, every level some model there takes. A harness that gives no list
 *  has the common ones. */
export function effortLevelsFor(models: readonly ListedModel[] | undefined, modelId: string): readonly HarnessModelEffort[] {
  if (!models) return COMMON_EFFORT_LEVELS
  const model = models.find((candidate) => candidate.id === modelId)
  if (model) return model.efforts
  const levels: HarnessModelEffort[] = []
  for (const { efforts } of models) {
    let place = 0
    for (const effort of efforts) {
      const known = levels.findIndex((level) => level.value === effort.value)
      if (known >= 0) place = known + 1
      else levels.splice(place++, 0, effort)
    }
  }
  return levels
}

/** A level in the picker's words: `xhigh` → `XHigh`, `ultra` → `Ultra`. */
export function effortLabel(effort: string): string {
  return effort === 'xhigh' ? 'XHigh' : effort.charAt(0).toUpperCase() + effort.slice(1)
}

/** The switch for persistent mode. Null where no model of the harness has it,
 *  and there is then no switch. `unavailableBecause` is set where only another
 *  model of the harness has it. */
export interface PersistentModeSwitch {
  unavailableBecause: string | null
}

export function persistentModeSwitch(models: readonly ListedModel[] | undefined, modelId: string): PersistentModeSwitch | null {
  const having = (models ?? []).filter((model) => model.supportsPersistent)
  if (having.length === 0) return null
  return { unavailableBecause: having.some((model) => model.id === modelId) ? null : onlyOn(having) }
}

function onlyOn(having: readonly ListedModel[]): string {
  const names = having.map((model) => model.name)
  return `Only on ${names.length > 2 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names.join(' and ')}`
}

/** The speeds to offer a model besides standard. Null where no model of the harness has
 *  one, and there is then no picker. `unavailableBecause` is set, and there are no
 *  tiers, where only other models of the harness have one. */
export interface SpeedPicker {
  tiers: readonly HarnessModelServiceTier[]
  unavailableBecause: string | null
}

export function speedPicker(models: readonly ListedModel[] | undefined, modelId: string): SpeedPicker | null {
  const having = (models ?? []).filter((model) => model.serviceTiers.length > 0)
  if (having.length === 0) return null
  const tiers = having.find((model) => model.id === modelId)?.serviceTiers ?? []
  return { tiers, unavailableBecause: tiers.length > 0 ? null : onlyOn(having) }
}

/** What a speed does and what it costs: "2x speed, increased usage." and, for one the
 *  plan does not cover, who pays. */
export function speedExplanation(tier: HarnessModelServiceTier): string {
  const does = tier.description ? `${tier.description.replace(/\.$/, '')}.` : ''
  return [does, tier.outsidePlan ? 'Your plan does not cover it: every call is paid from usage credits.' : ''].filter(Boolean).join(' ')
}

/** What persistent mode does, for the switch and the chip's mark. */
export const PERSISTENT_MODE_EXPLANATION =
  'The agent keeps working toward the goal by itself, resting between checks, until it is done or you stop it. It uses more tokens.'
