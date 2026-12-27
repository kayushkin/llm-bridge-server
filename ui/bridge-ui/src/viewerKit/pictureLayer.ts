// Pictures as versions beside a model, and outlines of either.

export interface LoadedPicture {
  image: HTMLImageElement
  width: number
  height: number
  /** The picture with its plain background cleared, made the first time it is asked for. */
  figure: HTMLCanvasElement | null
}

export async function loadPicture(bytes: Uint8Array, name: string): Promise<LoadedPicture> {
  const type = /\.jpe?g$/i.test(name) ? 'image/jpeg' : /\.webp$/i.test(name) ? 'image/webp' : /\.svg$/i.test(name) ? 'image/svg+xml' : 'image/png'
  const address = URL.createObjectURL(new Blob([bytes as Uint8Array<ArrayBuffer>], { type }))
  try {
    const image = new Image()
    image.src = address
    await image.decode()
    return { image, width: image.naturalWidth, height: image.naturalHeight, figure: null }
  } catch {
    throw new Error(`This browser could not draw ${name}.`)
  } finally {
    URL.revokeObjectURL(address)
  }
}

/** Marks the plain background: every pixel reached from the picture's edge over the
 *  edge's own color. A patch of that color inside the figure is not reached, so it stays
 *  part of the figure. How far a pixel may differ comes from how much the edge itself
 *  varies, because pale cloth on pale paper is only a little further off than the paper's
 *  grain. Null when the picture has transparency, which already says where the figure is. */
export function backgroundReachedFromEdge(pixels: Uint8ClampedArray, width: number, height: number): Uint8Array | null {
  const count = width * height
  for (let i = 0; i < count; i += 7) if (pixels[i * 4 + 3]! < 8) return null
  const edge: number[] = []
  for (let x = 0; x < width; x++) edge.push(x, (height - 1) * width + x)
  for (let y = 0; y < height; y++) edge.push(y * width, y * width + width - 1)
  const median = [0, 1, 2].map((channel) => {
    const values = edge.map((index) => pixels[index * 4 + channel]!).sort((a, b) => a - b)
    return values[values.length >> 1]!
  })
  const distance = (index: number) =>
    Math.abs(pixels[index * 4]! - median[0]!) + Math.abs(pixels[index * 4 + 1]! - median[1]!) + Math.abs(pixels[index * 4 + 2]! - median[2]!)
  const distances = edge.map(distance).sort((a, b) => a - b)
  const furthest = Math.min(90, Math.max(18, distances[Math.floor(distances.length * 0.9)]! * 2.5))

  const reached = new Uint8Array(count)
  const queue = new Int32Array(count)
  let tail = 0
  const visit = (index: number) => {
    if (reached[index] || distance(index) > furthest) return
    reached[index] = 1
    queue[tail++] = index
  }
  edge.forEach(visit)
  for (let head = 0; head < tail; head++) {
    const index = queue[head]!
    const x = index % width
    if (x > 0) visit(index - 1)
    if (x < width - 1) visit(index + 1)
    if (index >= width) visit(index - width)
    if (index < count - width) visit(index + width)
  }
  return reached
}

const FIGURE_LONG_SIDE = 2048

/** The picture with its background cleared, for tracing its outline. */
export function figureOf(picture: LoadedPicture): HTMLCanvasElement {
  if (picture.figure) return picture.figure
  const scale = Math.min(1, FIGURE_LONG_SIDE / Math.max(picture.width, picture.height))
  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.round(picture.width * scale))
  canvas.height = Math.max(1, Math.round(picture.height * scale))
  const context = canvas.getContext('2d', { willReadFrequently: true })!
  context.drawImage(picture.image, 0, 0, canvas.width, canvas.height)
  const data = context.getImageData(0, 0, canvas.width, canvas.height)
  const background = backgroundReachedFromEdge(data.data, canvas.width, canvas.height)
  if (background) {
    for (let i = 0; i < background.length; i++) if (background[i]) data.data[i * 4 + 3] = 0
    context.putImageData(data, 0, 0)
  }
  picture.figure = canvas
  return canvas
}

/** Replaces what is on a canvas with its outline: the shape spread by a few pixels, less
 *  the shape itself. `within` is where the picture was drawn; where the shape is cut off
 *  by the picture's own edge there is no outline to show. */
export function keepOutline(
  canvas: HTMLCanvasElement, context: CanvasRenderingContext2D, color: string, thickness: number,
  within: { left: number; top: number; width: number; height: number } | null,
) {
  const shape = document.createElement('canvas')
  shape.width = canvas.width
  shape.height = canvas.height
  shape.getContext('2d')!.drawImage(canvas, 0, 0)
  context.save()
  context.setTransform(1, 0, 0, 1, 0, 0)
  context.clearRect(0, 0, canvas.width, canvas.height)
  for (let i = 0; i < 16; i++) {
    const angle = (i / 16) * Math.PI * 2
    context.drawImage(shape, Math.cos(angle) * thickness, Math.sin(angle) * thickness)
  }
  context.globalCompositeOperation = 'source-in'
  context.fillStyle = color
  context.fillRect(0, 0, canvas.width, canvas.height)
  context.globalCompositeOperation = 'destination-out'
  context.drawImage(shape, 0, 0)
  if (within) {
    context.globalCompositeOperation = 'destination-in'
    context.fillRect(within.left + thickness, within.top + thickness, within.width - thickness * 2, within.height - thickness * 2)
  }
  context.restore()
}
