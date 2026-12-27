// The camera of the 3D viewer as plain numbers, and every way a person moves it. Pure, so
// each control is tested (test/cameraRig.test.ts) without a graphics card.
//
// A rig is where the camera looks from (`yaw`, `pitch`, in degrees), the point it looks
// at, and `size`: how much of the world, in the model's units, fits the height of the
// pane at that point. A flat lens and a perspective lens both show `size` there, so
// changing the lens does not change what is framed, and one rig can drive any number of
// linked panes.
//
// Yaw 0 looks at the front of a glTF model, which faces +Z. Yaw 90 looks at its own left.

export type Vector = readonly [number, number, number]

export interface Rig {
  yaw: number
  pitch: number
  target: Vector
  size: number
}

export interface Box {
  min: Vector
  max: Vector
}

/** The box round several boxes; null for none. */
export function boxAround(boxes: readonly Box[]): Box | null {
  if (boxes.length === 0) return null
  const each = (pick: (box: Box) => Vector, choose: (...values: number[]) => number): Vector => [
    choose(...boxes.map((box) => pick(box)[0])), choose(...boxes.map((box) => pick(box)[1])), choose(...boxes.map((box) => pick(box)[2])),
  ]
  return { min: each((box) => box.min, Math.min), max: each((box) => box.max, Math.max) }
}

const radians = (degrees: number) => (degrees * Math.PI) / 180

/** Straight up and straight down are allowed; past them the picture would flip over. */
const STEEPEST = 90

export function wrapDegrees(degrees: number): number {
  const wrapped = ((degrees % 360) + 360) % 360
  return wrapped > 180 ? wrapped - 360 : wrapped
}

/** The screen's own directions in the world: right, up, and from the target to the camera. */
export function screenAxes(rig: Pick<Rig, 'yaw' | 'pitch'>): { right: Vector; up: Vector; toCamera: Vector } {
  const yaw = radians(rig.yaw)
  const pitch = radians(rig.pitch)
  return {
    right: [Math.cos(yaw), 0, -Math.sin(yaw)],
    up: [-Math.sin(yaw) * Math.sin(pitch), Math.cos(pitch), -Math.cos(yaw) * Math.sin(pitch)],
    toCamera: [Math.sin(yaw) * Math.cos(pitch), Math.sin(pitch), Math.cos(yaw) * Math.cos(pitch)],
  }
}

export function addScaled(point: Vector, direction: Vector, amount: number): Vector {
  return [point[0] + direction[0] * amount, point[1] + direction[1] * amount, point[2] + direction[2] * amount]
}

export function dot(a: Vector, b: Vector): number {
  return a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
}

export function subtract(a: Vector, b: Vector): Vector {
  return [a[0] - b[0], a[1] - b[1], a[2] - b[2]]
}

/** Turns the model under a drag: it follows the pointer, so a drag to the right brings its
 *  left side round and a drag down shows its top. */
export function turnByPixels(rig: Rig, dx: number, dy: number): Rig {
  return turnByDegrees(rig, -dx * 0.5, dy * 0.4)
}

export function turnByDegrees(rig: Rig, yaw: number, pitch: number): Rig {
  return {
    ...rig,
    yaw: wrapDegrees(rig.yaw + yaw),
    pitch: Math.min(STEEPEST, Math.max(-STEEPEST, rig.pitch + pitch)),
  }
}

/** Slides the model across the screen with the pointer: up stays up and sideways stays
 *  sideways from any angle, looking down on it included. */
export function slideByPixels(rig: Rig, dx: number, dy: number, paneHeight: number): Rig {
  const perPixel = rig.size / Math.max(1, paneHeight)
  const { right, up } = screenAxes(rig)
  return { ...rig, target: addScaled(addScaled(rig.target, right, -dx * perPixel), up, dy * perPixel) }
}

export interface SizeLimits {
  smallest: number
  largest: number
}

export function sizeLimitsOf(box: Box): SizeLimits {
  const span = Math.max(1e-6, Math.hypot(...subtract(box.max, box.min)))
  return { smallest: span / 500, largest: span * 8 }
}

/** Zooms about the pointer, so what is under it stays there. `factor` above 1 comes
 *  closer; the offsets are pixels from the center of the pane, down positive. */
export function zoomAtPixels(rig: Rig, factor: number, offsetX: number, offsetY: number, paneHeight: number, limits: SizeLimits): Rig {
  const size = Math.min(limits.largest, Math.max(limits.smallest, rig.size / factor))
  const kept = (rig.size - size) / Math.max(1, paneHeight)
  const { right, up } = screenAxes(rig)
  return { ...rig, size, target: addScaled(addScaled(rig.target, right, offsetX * kept), up, -offsetY * kept) }
}

/** The rig that shows a whole box from one direction, with a little room around it. */
export function framing(box: Box, yaw: number, pitch: number, aspect: number, room = 1.12): Rig {
  const target: Vector = [(box.min[0] + box.max[0]) / 2, (box.min[1] + box.max[1]) / 2, (box.min[2] + box.max[2]) / 2]
  const { right, up } = screenAxes({ yaw, pitch })
  let halfWidth = 0
  let halfHeight = 0
  for (const x of [box.min[0], box.max[0]]) {
    for (const y of [box.min[1], box.max[1]]) {
      for (const z of [box.min[2], box.max[2]]) {
        const corner = subtract([x, y, z], target)
        halfWidth = Math.max(halfWidth, Math.abs(dot(corner, right)))
        halfHeight = Math.max(halfHeight, Math.abs(dot(corner, up)))
      }
    }
  }
  return { yaw, pitch, target, size: Math.max(1e-6, 2 * room * Math.max(halfHeight, halfWidth / Math.max(0.05, aspect))) }
}

/** Part of the way from one rig to another, turning the short way round. */
export function rigBetween(from: Rig, to: Rig, along: number): Rig {
  const mix = (a: number, b: number) => a + (b - a) * along
  return {
    yaw: wrapDegrees(from.yaw + wrapDegrees(to.yaw - from.yaw) * along),
    pitch: mix(from.pitch, to.pitch),
    target: [mix(from.target[0], to.target[0]), mix(from.target[1], to.target[1]), mix(from.target[2], to.target[2])],
    // Zoom is felt as a ratio, so half way between 1 and 4 is 2.
    size: Math.exp(mix(Math.log(from.size), Math.log(to.size))),
  }
}

/** How a picture beside or over a model follows the camera: it zooms with it, and slides
 *  by as much as the target has moved across the screen since the view was picked. */
export function pictureShift(rig: Rig, base: Rig, paneHeight: number): { scale: number; x: number; y: number } {
  const { right, up } = screenAxes(rig)
  const moved = subtract(rig.target, base.target)
  const pixelsPerUnit = paneHeight / rig.size
  return { scale: base.size / rig.size, x: -dot(moved, right) * pixelsPerUnit, y: dot(moved, up) * pixelsPerUnit }
}
