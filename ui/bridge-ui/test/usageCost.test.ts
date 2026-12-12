import { describe, expect, it } from 'vitest'
import type { ServiceSettings } from '@kayushkin/llm-bridge-types'
import { USD_PER_ACU_SETTING, addUsageCost, emptyUsageCost, usageCostNote, usageCostOf, usageCostText, usdPerAcuOf } from '../src/usageCost'

describe('usageCostOf', () => {
  it('converts ACUs to dollars at the price, and marks them converted', () => {
    expect(usageCostOf(0, 2, 2.25)).toEqual({ usd: 4.5, usdConverted: 4.5, acu: 2, acuConverted: 0, acuWithoutPrice: 0, usdWithoutPrice: 0 })
  })

  it('converts dollars to ACUs at the price', () => {
    expect(usageCostOf(4.5, 0, 2.25)).toEqual({ usd: 4.5, usdConverted: 0, acu: 2, acuConverted: 2, acuWithoutPrice: 0, usdWithoutPrice: 0 })
  })

  it('converts nothing without a price, and counts what it could not convert', () => {
    expect(usageCostOf(0, 2, 0)).toEqual({ usd: 0, usdConverted: 0, acu: 2, acuConverted: 0, acuWithoutPrice: 2, usdWithoutPrice: 0 })
    expect(usageCostOf(3, 0, 0)).toEqual({ usd: 3, usdConverted: 0, acu: 0, acuConverted: 0, acuWithoutPrice: 0, usdWithoutPrice: 3 })
  })

  it('keeps both when both were reported', () => {
    expect(usageCostOf(1, 0.5, 2.25)).toEqual({ usd: 1, usdConverted: 0, acu: 0.5, acuConverted: 0, acuWithoutPrice: 0, usdWithoutPrice: 0 })
  })
})

describe('usageCostText and usageCostNote', () => {
  it('marks a converted unit with ≈ and names the price', () => {
    const total = emptyUsageCost()
    addUsageCost(total, usageCostOf(1.2, 0, 2.25))
    addUsageCost(total, usageCostOf(0, 0.4, 2.25))
    expect(usageCostText(total)).toBe('≈$2.10 · ≈0.933 ACU')
    expect(usageCostNote(total, 2.25)).toBe('$0.900 converted from ACUs at $2.25 per ACU\n0.533 ACU converted from dollars at $2.25 per ACU')
  })

  it('shows ACUs alone, and says why, without a price', () => {
    const cost = usageCostOf(0, 0.037, 0)
    expect(usageCostText(cost)).toBe('0.037 ACU')
    expect(usageCostNote(cost, 0)).toBe('0.037 ACU not in dollars: no price per ACU is set')
  })
})

describe('usdPerAcuOf', () => {
  const described = (value: string): ServiceSettings => ({
    service: 'llm-bridge-server',
    kinds: [],
    settings: [{ key: USD_PER_ACU_SETTING, value, is_set: value !== '', kind: 'behavior', type: 'string', editable: true, required: false, default: '', source: 'stored', description: '' }],
  })

  it('reads a positive price and treats empty or non-positive values as unset', () => {
    expect(usdPerAcuOf(described('2.25'))).toBe(2.25)
    expect(usdPerAcuOf(described(''))).toBe(0)
    expect(usdPerAcuOf(described('-1'))).toBe(0)
  })
})
