import { describe, expect, it } from 'vitest'
import { constrainView, FITTED, fitWidthView, geometryOf, maxScaleOf, zoomAbout } from '../src/galleryGeometry'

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
})
