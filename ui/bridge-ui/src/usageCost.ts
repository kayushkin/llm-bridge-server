// What the Usage page and chat header say a piece of work cost, in dollars and
// in ACUs, from what the harness reported and the operator's price per ACU
// (llm-bridge-server's usage.devin.usd_per_acu). Devin reports ACUs and never
// dollars; Claude Code and Codex report dollars and never ACUs. Each figure the
// harness did not report is converted at that price and marked converted, so a
// reader can tell a measurement from an estimate. Without a price the other unit
// is left out rather than guessed, and counted as unconverted.

import type { ServiceSettings } from '@kayushkin/llm-bridge-types'

export const USD_PER_ACU_SETTING = 'usage.devin.usd_per_acu'

/** The price per ACU in a settings description: 0 when it is not set. */
export function usdPerAcuOf(described: ServiceSettings): number {
  const value = described.settings.find(setting => setting.key === USD_PER_ACU_SETTING)?.value ?? ''
  const price = parseFloat(value)
  return Number.isFinite(price) && price > 0 ? price : 0
}

/** A sum of cost in both units. `usd` and `acu` hold reported and converted
 *  figures together; `usdConverted` and `acuConverted` say how much of each was
 *  converted. `acuWithoutPrice` is ACUs reported while no price was set, and
 *  `usdWithoutPrice` dollars reported then, neither of which is in the other
 *  unit's total. */
export interface UsageCost {
  usd: number
  usdConverted: number
  acu: number
  acuConverted: number
  acuWithoutPrice: number
  usdWithoutPrice: number
}

export function emptyUsageCost(): UsageCost {
  return { usd: 0, usdConverted: 0, acu: 0, acuConverted: 0, acuWithoutPrice: 0, usdWithoutPrice: 0 }
}

/** One piece of work's cost from what was reported. A price of 0 or less is no
 *  price. */
export function usageCostOf(reportedUsd: number, reportedAcu: number, usdPerAcu: number): UsageCost {
  const cost = emptyUsageCost()
  const priced = usdPerAcu > 0
  cost.usd = reportedUsd
  cost.acu = reportedAcu
  if (reportedAcu > 0 && reportedUsd === 0) {
    if (priced) cost.usd = cost.usdConverted = reportedAcu * usdPerAcu
    else cost.acuWithoutPrice = reportedAcu
  }
  if (reportedUsd > 0 && reportedAcu === 0) {
    if (priced) cost.acu = cost.acuConverted = reportedUsd / usdPerAcu
    else cost.usdWithoutPrice = reportedUsd
  }
  return cost
}

/** Adds `more` into `total`. */
export function addUsageCost(total: UsageCost, more: UsageCost): void {
  total.usd += more.usd
  total.usdConverted += more.usdConverted
  total.acu += more.acu
  total.acuConverted += more.acuConverted
  total.acuWithoutPrice += more.acuWithoutPrice
  total.usdWithoutPrice += more.usdWithoutPrice
}

export function usageCostIsZero(cost: UsageCost): boolean {
  return cost.usd === 0 && cost.acu === 0
}

/** Dollars as the page writes them: cents, or a tenth of a cent under a dollar
 *  when `fine`. */
export function usdText(usd: number, fine = false): string {
  return `$${usd.toFixed(fine && usd < 1 ? 3 : 2)}`
}

export function acuText(acu: number): string {
  return `${acu.toFixed(acu < 10 ? 3 : 1)} ACU`
}

/** A cost in one line, each unit marked ≈ when any of it was converted:
 *  "$1.20 · ≈0.533 ACU". A unit with nothing in it is left out. */
export function usageCostText(cost: UsageCost, fine = false): string {
  const parts: string[] = []
  if (cost.usd > 0) parts.push(`${cost.usdConverted > 0 ? '≈' : ''}${usdText(cost.usd, fine)}`)
  if (cost.acu > 0) parts.push(`${cost.acuConverted > 0 ? '≈' : ''}${acuText(cost.acu)}`)
  return parts.join(' · ')
}

/** What a reader should know about how a cost was worked out, for its title:
 *  which parts were converted and at what price, and what has no price. Empty
 *  when everything was reported. */
export function usageCostNote(cost: UsageCost, usdPerAcu: number): string {
  const notes: string[] = []
  if (cost.usdConverted > 0) notes.push(`${usdText(cost.usdConverted, true)} converted from ACUs at ${usdText(usdPerAcu)} per ACU`)
  if (cost.acuConverted > 0) notes.push(`${acuText(cost.acuConverted)} converted from dollars at ${usdText(usdPerAcu)} per ACU`)
  if (cost.acuWithoutPrice > 0) notes.push(`${acuText(cost.acuWithoutPrice)} not in dollars: no price per ACU is set`)
  if (cost.usdWithoutPrice > 0) notes.push(`${usdText(cost.usdWithoutPrice, true)} not in ACUs: no price per ACU is set`)
  return notes.join('\n')
}
