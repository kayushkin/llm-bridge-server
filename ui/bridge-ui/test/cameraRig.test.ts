import { describe, expect, it } from 'vitest'
import {
  boxAround, framing, pictureShift, rigBetween, screenAxes, sizeLimitsOf, slideByPixels, subtract, dot, turnByDegrees, turnByPixels,
  wrapDegrees, zoomAtPixels, type Rig, type Vector,
} from '../src/viewerKit/cameraRig'

const rig: Rig = { yaw: 0, pitch: 0, target: [0, 1, 0], size: 2 }
const PANE = 500

/** Where a point of the world is on a pane, in pixels from its center, down positive. */
function onScreen(point: Vector, from: Rig) {
  const { right, up } = screenAxes(from)
  const offset = subtract(point, from.target)
  return { x: (dot(offset, right) * PANE) / from.size, y: (-dot(offset, up) * PANE) / from.size }
}

describe('turning', () => {
  it('brings the left side round when dragged to the right, and the top into view when dragged down', () => {
    const turned = turnByPixels(rig, 100, 50)
    expect(turned.yaw).toBeLessThan(0)
    expect(turned.pitch).toBeGreaterThan(0)
    expect(turned.target).toEqual(rig.target)
  })
  it('stops straight above and straight below', () => {
    expect(turnByDegrees(rig, 0, 400).pitch).toBe(90)
    expect(turnByDegrees(rig, 0, -400).pitch).toBe(-90)
  })
  it('keeps the turn between -180 and 180', () => {
    expect(wrapDegrees(270)).toBe(-90)
    expect(wrapDegrees(-190)).toBe(170)
    expect(wrapDegrees(180)).toBe(180)
  })
})

describe('moving', () => {
  const angles: [string, number, number][] = [
    ['the front', 0, 0], ['the back', 180, 0], ['one side', 90, 0], ['above', 0, 90], ['above and turned', 130, 75], ['below', -40, -90],
  ]
  it.each(angles)('follows the pointer up, down and across from %s', (_name, yaw, pitch) => {
    const from: Rig = { ...rig, yaw, pitch }
    const point: Vector = [0.2, 1.3, -0.1]
    const before = onScreen(point, from)
    const after = onScreen(point, slideByPixels(from, 30, -80, PANE))
    expect(after.x - before.x).toBeCloseTo(30, 6)
    expect(after.y - before.y).toBeCloseTo(-80, 6)
  })
})

describe('zooming', () => {
  it('keeps what is under the pointer where it is', () => {
    const from: Rig = { ...rig, yaw: 35, pitch: 40 }
    const { right, up } = screenAxes(from)
    const under: Vector = [0, 1, 2].map((axis) => from.target[axis]! + right[axis]! * 0.4 - up[axis]! * 0.2) as unknown as Vector
    const before = onScreen(under, from)
    const zoomed = zoomAtPixels(from, 1.7, before.x, before.y, PANE, { smallest: 0.001, largest: 100 })
    const after = onScreen(under, zoomed)
    expect(zoomed.size).toBeCloseTo(2 / 1.7)
    expect(after.x).toBeCloseTo(before.x, 6)
    expect(after.y).toBeCloseTo(before.y, 6)
  })
  it('stops at its limits without sliding away', () => {
    const limits = sizeLimitsOf({ min: [0, 0, 0], max: [1, 1, 1] })
    const furthest = { ...rig, size: limits.largest }
    expect(zoomAtPixels(furthest, 0.5, 100, 100, PANE, limits)).toEqual(furthest)
  })
})

describe('framing', () => {
  const box = { min: [-0.5, 0, -0.2], max: [0.5, 2, 0.2] } as const
  it('fits a tall box by its height and a narrow pane by its width', () => {
    expect(framing(box, 0, 0, 2, 1).size).toBeCloseTo(2)
    expect(framing(box, 0, 0, 0.25, 1).size).toBeCloseTo(4)
  })
  it('looks at its middle and fits its depth from above', () => {
    const above = framing(box, 0, 90, 1, 1)
    expect(above.target).toEqual([0, 1, 0])
    expect(above.size).toBeCloseTo(1)
  })
  it('joins boxes', () => {
    expect(boxAround([])).toBeNull()
    expect(boxAround([box, { min: [0, -1, 0], max: [3, 1, 0] }])).toEqual({ min: [-0.5, -1, -0.2], max: [3, 2, 0.2] })
  })
})

it('glides the short way round, halving the zoom as a ratio', () => {
  const half = rigBetween({ ...rig, yaw: 170, size: 1 }, { ...rig, yaw: -170, size: 4 }, 0.5)
  expect(Math.abs(half.yaw)).toBeCloseTo(180)
  expect(half.size).toBeCloseTo(2)
})

it('moves a picture beside the model by as much as the model moves', () => {
  const moved = zoomAtPixels(slideByPixels(rig, 40, -25, PANE), 2, 0, 0, PANE, { smallest: 0.001, largest: 100 })
  expect(pictureShift(moved, rig, PANE)).toEqual({ scale: 2, x: expect.closeTo(80, 6), y: expect.closeTo(-50, 6) })
})
