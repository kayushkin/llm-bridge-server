import type { Vector } from './cameraRig'
import vocabulary from './vocabulary.json'

/**
 * What a viewer shows: the subjects, the versions of each, and the angles worth looking
 * from. `bridge-viewer` writes one from a JSON file into a page, and the chat builds one
 * for a `.glb` opened on its own. Every file is named here and handed over separately
 * (`ViewerFiles`), so the same description works inside a page and inside the chat.
 */

export type FeatureName = keyof typeof vocabulary.features
export const FEATURE_NAMES = Object.keys(vocabulary.features) as FeatureName[]

export interface ViewDescription {
  name: string
  yaw?: number
  pitch?: number
  /** The point to look at. Left out, the middle of the model or of `part`. */
  target?: Vector
  /** How much height to show, in the model's units. Left out, enough for the model or `part`. */
  size?: number
  /** Frame this part, group of parts or bone. */
  part?: string
}

export interface VersionDescription {
  name: string
  note?: string
  /** A .glb. */
  model?: string
  /** A picture shown at every view that `pictures` does not name. */
  picture?: string
  /** Pictures for single views, by view name. */
  pictures?: Record<string, string>
  /** The part of `picture` to show at a view: x, y, width, height in its pixels. A crop
   *  covers the same height as its view's `size`, so art and model line up. */
  crops?: Record<string, readonly [number, number, number, number]>
}

export interface SubjectDescription {
  name: string
  note?: string
  versions: VersionDescription[]
  views?: ViewDescription[]
}

export type Look = 'painted' | 'clay' | 'flat' | 'normals' | 'checker' | 'see-through'
export type Layout = 'side-by-side' | 'slide' | 'overlay' | 'outline' | 'flicker' | 'difference'
export type Lighting = 'soft' | 'studio'
export type Lens = 'flat' | 'perspective'

export interface StartDescription {
  subject?: string
  versions?: string[]
  view?: string
  layout?: Layout
  look?: Look
  lighting?: Lighting
  lens?: Lens
  background?: string
  clip?: string
  play?: boolean
}

export interface ViewerDescription {
  /** Empty only inside a page that names the model itself. */
  title: string
  eyebrow?: string
  description?: string
  /** What one unit of the model is, for measurements. Meters in glTF. */
  unit?: string
  subjects: SubjectDescription[]
  views?: ViewDescription[]
  start?: StartDescription
  /** Named groups of parts. A name may end in `*`. */
  parts?: Record<string, string[]>
  features?: Partial<Record<FeatureName, boolean>>
}

/** Hands over a file the description names. */
export type ViewerFiles = (name: string) => Promise<Uint8Array>

/** The choices are listed once, in vocabulary.json, which `bridge-viewer` checks a
 *  description against. */
type Choice<V extends string> = { value: V; label: string }
export const LOOKS = vocabulary.looks as Choice<Look>[]
export const LAYOUTS = vocabulary.layouts as Choice<Layout>[]
export const LIGHTINGS = vocabulary.lightings as Choice<Lighting>[]
export const LENSES = vocabulary.lenses as Choice<Lens>[]
/** The angles offered when the description names none. */
export const STANDARD_VIEWS: readonly ViewDescription[] = vocabulary.views
/** Added to them for a model whose rig has a head. */
export const HEAD_VIEWS: readonly ViewDescription[] = vocabulary.headViews

export function matchesPartName(pattern: string, name: string): boolean {
  return pattern.endsWith('*') ? name.startsWith(pattern.slice(0, -1)) : pattern === name
}

/** A description for one model opened by itself, in a page that shows its name. */
export function describeSingleModel(filename: string): ViewerDescription {
  const name = filename.replace(/\.glb$/i, '')
  return { title: '', subjects: [{ name, versions: [{ name, model: filename }] }] }
}
