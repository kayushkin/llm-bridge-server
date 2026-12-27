// Draws the marks of imageMarkup.ts. The editor and the exported copy both call
// `drawMarks`, so what is sent is what was on screen.

import type { Size } from './galleryGeometry'
import {
  exportScale, noteRadius, strokeUnit, textHeight, withoutBlankWords,
  type Mark, type Markup, type Point, type Rectangle,
} from './imageMarkup'

const LINE = 'round' as const

function strokePath(context: CanvasRenderingContext2D, points: readonly Point[]) {
  context.beginPath()
  context.moveTo(points[0]!.x, points[0]!.y)
  if (points.length === 1) context.lineTo(points[0]!.x + 0.01, points[0]!.y)
  // A curve through the midpoints, so a quick stroke does not show its corners.
  for (let i = 1; i < points.length - 1; i++) {
    const point = points[i]!
    const next = points[i + 1]!
    context.quadraticCurveTo(point.x, point.y, (point.x + next.x) / 2, (point.y + next.y) / 2)
  }
  const last = points.at(-1)!
  context.lineTo(last.x, last.y)
  context.stroke()
}

/** A thin dark or light edge under a colored line, so it reads on any picture. */
function withEdge(context: CanvasRenderingContext2D, color: string, width: number, draw: () => void) {
  context.lineCap = LINE
  context.lineJoin = LINE
  context.strokeStyle = color.toLowerCase() === '#ffffff' ? 'rgb(0 0 0 / 65%)' : 'rgb(255 255 255 / 75%)'
  context.lineWidth = width * 1.7
  draw()
  context.strokeStyle = color
  context.lineWidth = width
  draw()
}

export function textFont(height: number): string {
  return `700 ${height}px system-ui, sans-serif`
}

function drawMark(context: CanvasRenderingContext2D, mark: Mark, unit: number, noteNumber: number) {
  const width = unit * mark.weight
  switch (mark.kind) {
    case 'highlight':
      context.save()
      context.globalAlpha = 0.38
      context.lineCap = LINE
      context.lineJoin = LINE
      context.strokeStyle = mark.color
      context.lineWidth = width * 6
      strokePath(context, mark.points)
      context.restore()
      return
    case 'pen':
      withEdge(context, mark.color, width, () => strokePath(context, mark.points))
      return
    case 'arrow': {
      const angle = Math.atan2(mark.to.y - mark.from.y, mark.to.x - mark.from.x)
      const length = Math.hypot(mark.to.x - mark.from.x, mark.to.y - mark.from.y)
      const head = Math.min(length * 0.6, width * 5.5)
      withEdge(context, mark.color, width, () => {
        context.beginPath()
        context.moveTo(mark.from.x, mark.from.y)
        context.lineTo(mark.to.x, mark.to.y)
        for (const side of [-0.5, 0.5]) {
          context.moveTo(mark.to.x, mark.to.y)
          context.lineTo(mark.to.x - Math.cos(angle + side) * head, mark.to.y - Math.sin(angle + side) * head)
        }
        context.stroke()
      })
      return
    }
    case 'box':
      withEdge(context, mark.color, width, () => {
        context.strokeRect(mark.from.x, mark.from.y, mark.to.x - mark.from.x, mark.to.y - mark.from.y)
      })
      return
    case 'ellipse':
      withEdge(context, mark.color, width, () => {
        context.beginPath()
        context.ellipse(
          (mark.from.x + mark.to.x) / 2, (mark.from.y + mark.to.y) / 2,
          Math.abs(mark.to.x - mark.from.x) / 2, Math.abs(mark.to.y - mark.from.y) / 2,
          0, 0, Math.PI * 2,
        )
        context.stroke()
      })
      return
    case 'text': {
      const height = textHeight(unit, mark.weight)
      context.font = textFont(height)
      context.textBaseline = 'top'
      context.textAlign = 'left'
      context.lineJoin = LINE
      context.lineWidth = height * 0.22
      context.strokeStyle = mark.color.toLowerCase() === '#ffffff' ? 'rgb(0 0 0 / 75%)' : 'rgb(255 255 255 / 85%)'
      context.fillStyle = mark.color
      mark.text.split('\n').forEach((line, i) => {
        context.strokeText(line, mark.at.x, mark.at.y + i * height * 1.25)
        context.fillText(line, mark.at.x, mark.at.y + i * height * 1.25)
      })
      return
    }
    case 'note': {
      const radius = noteRadius(unit)
      context.beginPath()
      context.arc(mark.at.x, mark.at.y, radius, 0, Math.PI * 2)
      context.fillStyle = mark.color
      context.fill()
      context.lineWidth = radius * 0.16
      context.strokeStyle = 'white'
      context.stroke()
      context.fillStyle = mark.color.toLowerCase() === '#ffffff' || mark.color.toLowerCase() === '#ffd43b' ? '#111' : '#fff'
      context.font = `800 ${radius * 1.15}px system-ui, sans-serif`
      context.textAlign = 'center'
      context.textBaseline = 'middle'
      context.fillText(String(noteNumber), mark.at.x, mark.at.y + radius * 0.06)
    }
  }
}

/** Draws the marks in the picture's own coordinates; the caller sets the transform. */
export function drawMarks(context: CanvasRenderingContext2D, markup: Markup, size: Size) {
  const unit = strokeUnit(size)
  let noteNumber = 0
  for (const mark of markup.marks) {
    if (mark.kind === 'note') noteNumber++
    context.save()
    drawMark(context, mark, unit, noteNumber)
    context.restore()
  }
}

/** The marked-up copy as a file's bytes: the cropped picture with the marks drawn in.
 *  `opaque` pictures such as photographs go out as JPEG, everything else as PNG. */
export async function exportMarkedUpPicture(
  picture: CanvasImageSource, size: Size, markup: Markup, format: 'image/png' | 'image/jpeg',
): Promise<Blob> {
  const shown = withoutBlankWords(markup)
  const area: Rectangle = shown.crop ?? { x: 0, y: 0, ...size }
  const scale = exportScale(area)
  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.round(area.width * scale))
  canvas.height = Math.max(1, Math.round(area.height * scale))
  const context = canvas.getContext('2d')
  if (!context) throw new Error('This browser gave no canvas to draw the picture on.')
  context.imageSmoothingQuality = 'high'
  context.setTransform(canvas.width / area.width, 0, 0, canvas.height / area.height, 0, 0)
  context.translate(-area.x, -area.y)
  context.drawImage(picture, 0, 0, size.width, size.height)
  drawMarks(context, shown, size)
  const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, format, 0.92))
  if (!blob) throw new Error(`This browser could not write a picture of ${canvas.width} × ${canvas.height}.`)
  return blob
}
