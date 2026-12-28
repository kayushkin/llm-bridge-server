import { describe, expect, it } from 'vitest'
import {
  SHARED_IMAGE_LIMITS,
  drawnMediaSize,
  parseMediaSizes,
  serializeMediaSizes,
  statedMediaSize,
  withMediaSize,
} from '../src/sharedMediaSizes'

describe('the sizes of shared pictures', () => {
  it('fits a picture inside the limits and keeps its shape', () => {
    expect(drawnMediaSize({ width: 1440, height: 720 }, SHARED_IMAGE_LIMITS)).toEqual({ width: 360, height: 180 })
    expect(drawnMediaSize({ width: 1000, height: 2400 }, SHARED_IMAGE_LIMITS)).toEqual({ width: 100, height: 240 })
  })

  it('never draws a small picture larger than it is', () => {
    expect(drawnMediaSize({ width: 32, height: 32 }, SHARED_IMAGE_LIMITS)).toEqual({ width: 32, height: 32 })
  })

  it('keeps the largest place for a picture never seen', () => {
    expect(drawnMediaSize(undefined, SHARED_IMAGE_LIMITS)).toEqual(SHARED_IMAGE_LIMITS)
  })

  it('takes the size a file’s record states, and none from a record that states none', () => {
    expect(statedMediaSize({ width_pixels: 1600, height_pixels: 900 })).toEqual({ width: 1600, height: 900 })
    expect(statedMediaSize({})).toBeUndefined()
  })

  it('reads back what it stored', () => {
    const sizes = withMediaSize(new Map(), 'a', { width: 3, height: 4 })
    expect(parseMediaSizes(serializeMediaSizes(sizes))).toEqual(sizes)
  })

  it('reads a store it cannot use as empty, and skips rows that hold no size', () => {
    expect(parseMediaSizes(null).size).toBe(0)
    expect(parseMediaSizes('not json').size).toBe(0)
    expect(parseMediaSizes('{"a":1}').size).toBe(0)
    expect([...parseMediaSizes('[["a",3,4],["b",0,4],["c"],null]').keys()]).toEqual(['a'])
  })

  it('forgets the oldest past the limit, and moves a size seen again to the end', () => {
    let sizes = new Map([['a', { width: 1, height: 1 }], ['b', { width: 1, height: 1 }]])
    sizes = withMediaSize(sizes, 'a', { width: 2, height: 2 }, 2)
    sizes = withMediaSize(sizes, 'c', { width: 3, height: 3 }, 2)
    expect([...sizes.keys()]).toEqual(['a', 'c'])
  })
})
