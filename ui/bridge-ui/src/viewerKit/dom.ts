// A small set of helpers for building the viewer's controls without a framework, since it
// also runs inside a page that carries nothing else.

type Attributes = Record<string, string | number | boolean | undefined>

export function make<K extends keyof HTMLElementTagNameMap>(
  tag: K, attributes: Attributes = {}, ...children: (Node | string)[]
): HTMLElementTagNameMap[K] {
  const element = document.createElement(tag)
  for (const [name, value] of Object.entries(attributes)) {
    if (value === undefined || value === false) continue
    element.setAttribute(name, value === true ? '' : String(value))
  }
  element.append(...children)
  return element
}

const icons = {
  turn: 'M4 12a8 8 0 0113.7-5.6L20 9M20 4v5h-5M20 12a8 8 0 01-13.7 5.6L4 15',
  move: 'M12 3v18M3 12h18M9 6l3-3 3 3M9 18l3 3 3-3M6 9l-3 3 3 3M18 9l3 3-3 3',
  play: 'M7 4l13 8-13 8z',
  pause: 'M7 4v16M17 4v16',
  note: 'M4 4h16v12h-8l-5 4v-4H4zM11 8l1.5-1v6',
  measure: 'M3 17L17 3l4 4L7 21zM7 13l2 2M10 10l3 3M13 7l2 2',
  panel: 'M3 4h18v16H3zM15 4v16',
  reset: 'M4 4v6h6M4.6 15a8 8 0 101.8-8.5L4 10',
  save: 'M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5',
  markUp: 'M4 20l1-5L16 4l4 4L9 19zM14 6l4 4',
  close: 'M5 5l14 14M19 5L5 19',
} as const

export type IconName = keyof typeof icons

export function icon(name: IconName): SVGSVGElement {
  const namespace = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(namespace, 'svg')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('aria-hidden', 'true')
  svg.classList.add('vk-icon')
  const path = document.createElementNS(namespace, 'path')
  path.setAttribute('d', icons[name])
  svg.append(path)
  return svg
}
