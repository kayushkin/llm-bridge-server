export const MIN_SCALE = 1
/** The most zoom over the fitted size; a tall image may go further — see `maxScaleOf`. */
const MAX_SCALE = 16
/** How far past its own pixels an image may be zoomed. */
const MAX_PIXEL_ZOOM = 4
/** Space kept around an image fitted to its pane, in px. */
const PANE_MARGIN = 12
export interface View {
  scale: number
  /** Pan in screen pixels, from the center of the pane. */
  x: number
  y: number
}

export const FITTED: View = { scale: 1, x: 0, y: 0 }

export function clamp(value: number, low: number, high: number): number {
  return Math.min(high, Math.max(low, value))
}

export interface Size {
  width: number
  height: number
}

/** Where an image sits in its pane: its own size, the pane's, and the size it is drawn
 *  at fitted whole (never larger than its own pixels). Zoom multiplies the fitted size,
 *  so the browser redraws the picture at each zoom rather than stretching a small copy. */
export interface PaneGeometry {
  natural: Size
  pane: Size
  fitted: Size
}

export function geometryOf(natural: Size, pane: Size): PaneGeometry {
  const fit = Math.max(0, Math.min(
    1,
    (pane.width - 2 * PANE_MARGIN) / natural.width,
    (pane.height - 2 * PANE_MARGIN) / natural.height,
  ))
  return { natural, pane, fitted: { width: natural.width * fit, height: natural.height * fit } }
}

/** The most an image may be zoomed: 16 times its fitted size, or enough to show its
 *  own pixels four times over, whichever is more — a 20,000-pixel page fitted whole
 *  needs far more than 16 to read. */
export function maxScaleOf(geometry: PaneGeometry | undefined): number {
  if (!geometry || geometry.fitted.width === 0) return MAX_SCALE
  return Math.max(MAX_SCALE, (MAX_PIXEL_ZOOM * geometry.natural.width) / geometry.fitted.width)
}

/** The view after zooming to `scale` about a point given relative to the pane's
 *  center, so the spot under the pointer stays under it. */
export function zoomAbout(view: View, scale: number, pointX: number, pointY: number, maxScale: number): View {
  const next = clamp(scale, MIN_SCALE, maxScale)
  if (next === MIN_SCALE) return FITTED
  const ratio = next / view.scale
  return { scale: next, x: pointX - (pointX - view.x) * ratio, y: pointY - (pointY - view.y) * ratio }
}

/** The view that fills the pane's width with the image and shows its top. */
export function fitWidthView(geometry: PaneGeometry): View {
  const { fitted, pane } = geometry
  if (fitted.width === 0) return FITTED
  const scale = clamp((pane.width - 2 * PANE_MARGIN) / fitted.width, MIN_SCALE, maxScaleOf(geometry))
  if (scale === MIN_SCALE) return FITTED
  return { scale, x: 0, y: Math.max(0, PANE_MARGIN - pane.height / 2 + (fitted.height * scale) / 2) }
}


/** Keep each edge reachable and center any axis that fits in the pane. */
export function constrainView(view: View, geometry: PaneGeometry): View {
  const { pane, fitted } = geometry
  const scale = clamp(view.scale, MIN_SCALE, maxScaleOf(geometry))
  if (scale === MIN_SCALE) return FITTED
  const horizontal = Math.max(0, (fitted.width * scale - pane.width) / 2 + PANE_MARGIN)
  const vertical = Math.max(0, (fitted.height * scale - pane.height) / 2 + PANE_MARGIN)
  return { scale, x: clamp(view.x, -horizontal, horizontal), y: clamp(view.y, -vertical, vertical) }
}
