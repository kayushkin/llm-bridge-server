// The script of a page `bridge-viewer` builds (scripts/build-viewer-page.mjs bundles it).
// It opens the description and the files the page carries, and talks to the chat when the
// page is shown in one.

import { readArchivedFile, type Archive } from './archive'
import { isHostMessage, pageMessage } from './hostMessages'
import { mountViewer, type MountedViewer, type ShowRequest } from './viewer'
import type { ViewerDescription } from './viewerDescription'

export interface SheetCell {
  label: string
  show: ShowRequest
}

/** What the page's own script and `bridge-viewer check` find on `window`. */
export interface ViewerKit extends MountedViewer {
  /** Several views in one picture, each with its label: a PNG as a data URL. */
  contactSheet(cells: SheetCell[], cellWidth: number, columns: number): Promise<string>
  /** One view as a PNG data URL. */
  picture(show: ShowRequest): Promise<string>
}

declare global {
  interface Window { viewerKit: ViewerKit }
}

function written<T>(id: string): T {
  const element = document.getElementById(id)
  if (!element) throw new Error(`This page has no ${id}.`)
  return JSON.parse(element.textContent!) as T
}

function dataAddress(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(reader.result as string)
    reader.onerror = () => reject(reader.error ?? new Error('The picture could not be read back.'))
    reader.readAsDataURL(blob)
  })
}

const description = written<ViewerDescription>('viewer-description')
const archive = written<Archive>('viewer-archive')
const viewer = mountViewer(document.getElementById('viewer')!, description, (name) => readArchivedFile(archive, name), { keysFrom: document })

async function contactSheet(cells: SheetCell[], cellWidth: number, columns: number): Promise<string> {
  const heading = 30
  let sheet: { canvas: HTMLCanvasElement; context: CanvasRenderingContext2D; cellHeight: number } | null = null
  for (const [index, cell] of cells.entries()) {
    await viewer.show(cell.show)
    const picture = await createImageBitmap(await viewer.snapshot())
    if (!sheet) {
      const cellHeight = Math.round((cellWidth * picture.height) / picture.width)
      const canvas = document.createElement('canvas')
      canvas.width = columns * cellWidth
      canvas.height = Math.ceil(cells.length / columns) * (cellHeight + heading)
      const context = canvas.getContext('2d')!
      context.fillStyle = '#17302f'
      context.fillRect(0, 0, canvas.width, canvas.height)
      context.imageSmoothingQuality = 'high'
      sheet = { canvas, context, cellHeight }
    }
    const x = (index % columns) * cellWidth
    const y = Math.floor(index / columns) * (sheet.cellHeight + heading)
    sheet.context.fillStyle = '#fdf8ee'
    sheet.context.font = '700 17px system-ui, sans-serif'
    sheet.context.textBaseline = 'middle'
    sheet.context.fillText(cell.label, x + 10, y + heading / 2, cellWidth - 20)
    sheet.context.drawImage(picture, x + 1, y + heading, cellWidth - 2, sheet.cellHeight - 2)
    picture.close()
  }
  if (!sheet) throw new Error('A contact sheet needs at least one view.')
  return sheet.canvas.toDataURL('image/png')
}

window.viewerKit = {
  ...viewer,
  contactSheet,
  picture: async (show) => {
    await viewer.show(show)
    return dataAddress(await viewer.snapshot())
  },
}

if (window.parent !== window) {
  // The page's origin is opaque and the chat's is not the page's business, so no origin is
  // named; what is sent is a picture the person asked to send.
  const say = (message: Parameters<typeof pageMessage>[0]) => window.parent.postMessage(pageMessage(message), '*')
  window.addEventListener('message', (event) => {
    if (event.source !== window.parent || !isHostMessage(event.data)) return
    viewer.setHost({
      markUp: (picture, name, showing) => say({ type: 'mark-up', picture, name, showing }),
      close: () => say({ type: 'close' }),
    })
  })
  say({ type: 'ready' })
}
