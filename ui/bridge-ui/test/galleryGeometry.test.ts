import { describe, expect, it } from 'vitest'
import { actualSizeView, constrainView, FITTED, fitWidthView, geometryOf, maxScaleOf, viewAfterZoomKey, zoomAbout, zoomedView } from '../src/galleryGeometry'

describe('Image gallery', () => {
  const pane = { width: 824, height: 624 }
  const landscape = geometryOf({ width: 1600, height: 1200 }, pane)

  it('keeps the point under the cursor fixed as the user zooms', () => {
    const enlarged = zoomAbout(FITTED, 2, 110, -75, maxScaleOf(landscape))
    expect(enlarged).toEqual({ scale: 2, x: -110, y: 75 })
    expect(zoomAbout(enlarged, 1, 110, -75, maxScaleOf(landscape))).toEqual(FITTED)
  })

  it('keeps an edge visible after dragging past either corner', () => {
    expect(constrainView({ scale: 2, x: 5000, y: -5000 }, landscape)).toEqual({ scale: 2, x: 400, y: -300 })
    expect(constrainView({ scale: 2, x: -5000, y: 5000 }, landscape)).toEqual({ scale: 2, x: -400, y: 300 })
  })

  it('opens a long page at the top and keeps it centered horizontally', () => {
    const tall = geometryOf({ width: 400, height: 6000 }, pane)
    const width = fitWidthView(tall)
    expect(width).toEqual({ scale: 20, x: 0, y: 5700 })
    expect(constrainView({ ...width, x: 99, y: 20000 }, tall)).toEqual(width)
  })

  it('centers short images on both axes when fitting their width', () => {
    const small = geometryOf({ width: 200, height: 50 }, pane)
    expect(fitWidthView(small)).toEqual({ scale: 4, x: 0, y: 0 })
  })

  it('zooms in and out by the same step, and out no further than the whole picture', () => {
    const closer = zoomedView(FITTED, 'in', landscape)
    expect(closer.scale).toBe(1.25)
    expect(zoomedView(closer, 'out', landscape)).toEqual(FITTED)
    expect(zoomedView(FITTED, 'out', landscape)).toEqual(FITTED)
  })

  it('answers the zoom keys and leaves every other key alone', () => {
    expect(actualSizeView(landscape)).toEqual({ scale: 2, x: 0, y: 0 })
    expect(viewAfterZoomKey('1', FITTED, landscape)).toEqual(actualSizeView(landscape))
    expect(viewAfterZoomKey('0', actualSizeView(landscape), landscape)).toEqual(FITTED)
    expect(viewAfterZoomKey('W', FITTED, landscape)).toEqual(fitWidthView(landscape))
    expect(viewAfterZoomKey('s', FITTED, landscape)).toBeNull()
  })
})
