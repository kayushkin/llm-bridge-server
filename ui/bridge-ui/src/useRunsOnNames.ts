import { useMemo } from 'react'
import { useModels } from '@kayushkin/chat-core'
import type { RunsOnNames } from './sessionHandoff'
import { useBridgeHarnesses } from './useBridgeHarnesses'

/** Names harnesses by the harness registry's label and models by model-store's short
 *  name, each by its id where the registry has no such name. */
export function useRunsOnNames(): RunsOnNames {
  const { harnessMap } = useBridgeHarnesses()
  const models = useModels()
  return useMemo(() => {
    const shortNames = new Map(models.map(model => [model.value, model.shortName]))
    return {
      harnessLabel: harness => harnessMap.get(harness)?.label || harness,
      modelName: model => shortNames.get(model) || model,
    }
  }, [harnessMap, models])
}
