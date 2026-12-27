import {
  boxAround, dot, framing, pictureShift, rigBetween, screenAxes, sizeLimitsOf, slideByPixels, subtract, turnByDegrees,
  turnByPixels, zoomAtPixels, type Box, type Rig, type Vector,
} from './cameraRig'
import { icon, make, type IconName } from './dom'
import { ModelStage, type CutPlane, type DrawSettings, type LoadedModel, type ModelPart, type SurfacePoint } from './modelStage'
import { figureOf, keepOutline, loadPicture, type LoadedPicture } from './pictureLayer'
import {
  HEAD_VIEWS, LAYOUTS, LENSES, LIGHTINGS, LOOKS, STANDARD_VIEWS, matchesPartName,
  type FeatureName, type Layout, type Lens, type Lighting, type Look, type SubjectDescription, type VersionDescription,
  type ViewDescription, type ViewerDescription, type ViewerFiles,
} from './viewerDescription'
import { VIEWER_STYLES } from './viewerStyles'
import * as THREE from 'three'

/**
 * The viewer: models and pictures side by side under one camera, with everything past
 * viewers had that proved worth keeping. `mountViewer` fills an element with it. A page
 * `bridge-viewer` builds calls it (`page.ts`), and so does the chat for a `.glb` opened on
 * its own (`components/ModelViewer.tsx`).
 *
 * A control is drawn when its feature is on in the description (`features.json`, all on
 * unless turned off) and the files have something for it to act on: no clips, no Play.
 */

/** What the surroundings can do that a page cannot do itself. */
export interface ViewerHost {
  /** Opens the picture editor on a snapshot. */
  markUp(picture: Blob, name: string, showing: string): void
  /** Leaves the viewer. */
  close?(): void
}

export interface ViewerExtension {
  (api: ViewerApi): void
}

/** What a page's own script can use (`viewerKit.extend`). */
export interface ViewerApi {
  THREE: typeof THREE
  /** Calls back with each model once it is loaded. */
  onModel(callback: (model: LoadedModel, version: VersionDescription, subject: SubjectDescription) => void): void
  /** Calls back before each picture is drawn; `seconds` since the last one. */
  onFrame(callback: (seconds: number) => void): void
  /** Draws again, for a change made outside `onFrame`. */
  redraw(): void
  /** Keeps drawing, for something that moves by itself. */
  keepMoving(moving: boolean): void
  addButton(options: { label: string; title?: string; pressed?: () => boolean; onPress: () => void }): HTMLButtonElement
  addSlider(options: { label: string; minimum?: number; maximum?: number; step?: number; value: number; onChange: (value: number) => void }): HTMLInputElement
  addSelect(options: { label: string; choices: string[]; value?: string; onChange: (value: string) => void }): HTMLSelectElement
  /** A folded section in the side panel. */
  addSection(title: string, content: Node): void
}

export interface ShowRequest {
  subject?: string
  versions?: string[]
  view?: string
  look?: Look
  layout?: Layout
  meshLines?: boolean
  clip?: string | null
  phase?: number
}

export interface MountedViewer {
  /** Settles when the first subject is on screen; rejects when a file could not be opened. */
  ready: Promise<void>
  setHost(host: ViewerHost | null): void
  extend(extension: ViewerExtension): void
  /** Sets what is shown and waits until it is drawn. */
  show(request: ShowRequest): Promise<void>
  snapshot(): Promise<Blob>
  /** Reads the models on screen again, and leaves the camera and every setting alone. */
  refresh(): Promise<void>
  /** What is on screen in words, precise enough to draw the same view again. */
  showing(): string
  /** What `show` can be asked for: each subject, with the names of its views. */
  subjects(): { subject: string; views: string[] }[]
  dispose(): void
}

type Content =
  | { kind: 'model'; model: LoadedModel }
  | { kind: 'picture'; picture: LoadedPicture }
  /** Laid over a model from an angle nobody drew, a picture would only mislead. */
  | { kind: 'not drawn' }

interface Version {
  description: VersionDescription
  subject: SubjectDescription
  /** The files opened so far, by name. */
  model: LoadedModel | null
  pictures: Map<string, LoadedPicture>
  opening: Promise<void> | null
  problem: string | null
}

type Place = { kind: 'surface'; point: SurfacePoint } | { kind: 'picture'; x: number; y: number }

interface Pin {
  version: Version
  view: string
  place: Place
  text: string
}

interface Pane {
  version: Version
  element: HTMLDivElement
  canvas: HTMLCanvasElement
  context: CanvasRenderingContext2D
  overlay: SVGSVGElement
  pins: HTMLDivElement
  label: HTMLDivElement
  message: HTMLDivElement
}

const BACKGROUNDS = [
  { value: '#f2eada', label: 'Paper' },
  { value: '#ffffff', label: 'White' },
  { value: '#8d9296', label: 'Gray' },
  { value: '#1b1e24', label: 'Dark' },
]

const HINT = 'Drag to turn · Right-drag or two fingers to move it up, down and across · Wheel or pinch to zoom'
const CONTROLS: readonly (readonly [string, string])[] = [
  ['Turn', 'Drag, or ← →'],
  ['Move it', 'Right-drag, Shift-drag or two fingers; ↑ ↓; Shift with the arrows for the rest'],
  ['Zoom', 'Wheel, pinch, + and −'],
  ['Up and down', 'The slider on the left, or Shift and the wheel'],
  ['Center a spot', 'Double-press it'],
  ['Back to the view', '0, or double-press beside the model'],
  ['Pick a view', '1 to 9'],
  ['Note, measure', 'N, M'],
  ['Play or pause', 'Space'],
]
/** The model's own sides. Looked at from the top or underneath it keeps the way it was turned. */
const COMPASS_ENDS: readonly { label: string; title: string; axis: Vector; yaw?: number; pitch: number }[] = [
  { label: 'F', title: 'Front', axis: [0, 0, 1], yaw: 0, pitch: 0 },
  { label: 'B', title: 'Back', axis: [0, 0, -1], yaw: 180, pitch: 0 },
  { label: 'L', title: 'Its left', axis: [1, 0, 0], yaw: 90, pitch: 0 },
  { label: 'R', title: 'Its right', axis: [-1, 0, 0], yaw: -90, pitch: 0 },
  { label: 'T', title: 'Top', axis: [0, 1, 0], pitch: 90 },
  { label: 'U', title: 'Underneath', axis: [0, -1, 0], pitch: -90 },
]
const OUTLINE_COLOR = '#0fa388'
const NOT_DRAWN = 'not drawn from here'
const PIXELS_ACROSS = 2600

let stylesAdded = false

/** `keysFrom` is what the keyboard controls listen on: the viewer itself unless a page
 *  with nothing else in it hands over the whole document. */
export function mountViewer(
  container: HTMLElement, description: ViewerDescription, files: ViewerFiles, { keysFrom }: { keysFrom?: Document } = {},
): MountedViewer {
  if (!stylesAdded) {
    document.head.append(make('style', {}, VIEWER_STYLES))
    stylesAdded = true
  }
  const viewer = new Viewer(container, description, files, keysFrom ?? null)
  return {
    ready: viewer.ready,
    setHost: (host) => viewer.setHost(host),
    extend: (extension) => extension(viewer.api),
    show: (request) => viewer.show(request),
    snapshot: () => viewer.snapshot(),
    refresh: () => viewer.refresh(),
    showing: () => viewer.describeShowing(),
    subjects: () => viewer.subjectChoices(),
    dispose: () => viewer.dispose(),
  }
}

const letter = (index: number) => String.fromCharCode(65 + index)
const round = (value: number, places = 3) => Number(value.toFixed(places)).toString()

class Viewer {
  readonly ready: Promise<void>
  readonly api: ViewerApi
  private readonly root: HTMLDivElement
  private readonly stage = new ModelStage()
  private readonly subjects: { description: SubjectDescription; versions: Version[] }[]
  private host: ViewerHost | null = null
  private panes: Pane[] = []
  private readonly syncers: (() => void)[] = []
  private readonly stops: (() => void)[] = []
  private readonly modelCallbacks: Parameters<ViewerApi['onModel']>[0][] = []
  private readonly frameCallbacks: ((seconds: number) => void)[] = []

  // What is on screen. `sync` draws the controls from these, so nothing else has to agree.
  private subjectIndex = 0
  private shown: Version[] = []
  private layout: Layout = 'side-by-side'
  private blindOrder: Version[] | null = null
  private view = ''
  private rig: Rig = { yaw: 0, pitch: 0, target: [0, 0, 0], size: 1 }
  /** The rig the view opened with, which pictures are lined up against. */
  private base: Rig = this.rig
  private dragMode: 'turn' | 'move' = 'turn'
  private tool: 'look' | 'note' | 'measure' = 'look'
  private readonly settings: DrawSettings = {
    look: 'painted', meshLines: false, lighting: 'soft', lightAngle: 0, brightness: 1, lens: 'perspective', bones: false, cut: null, selected: null,
  }
  private background: string
  private split = 0.5
  private opacity = 0.5
  private flickerOn = false
  private clip: string | null = null
  private phase = 0
  private speed = 1
  private playing = false
  private turning = false
  private keptMoving = false
  private pins: Pin[] = []
  private measured: { version: Version; points: SurfacePoint[] } | null = null
  private drawerOpen: boolean

  private frame = 0
  private lastDrawn = 0
  private glide: { from: Rig; to: Rig; start: number } | null = null
  private padStep: ((seconds: number) => void) | null = null
  private flicker: ReturnType<typeof setInterval> | null = null
  private disposed = false
  private readonly drawn: (() => void)[] = []

  private readonly stageElement = make('div', { class: 'vk-stage', role: 'group', 'aria-label': '3D view. Arrow keys turn it and move it up and down.' })
  private readonly drawer = make('aside', { class: 'vk-drawer', 'aria-label': 'Viewer options' })
  private readonly tools = make('div', { class: 'vk-tools' })
  /** Shown until the first press. */
  private readonly hint = make('div', { class: 'vk-hint' }, HINT)
  private readonly divider = make('div', { class: 'vk-divider', role: 'slider', tabindex: 0, 'aria-label': 'Move the divide', 'aria-valuemin': 0, 'aria-valuemax': 100 })
  private readonly extras = make('div', { class: 'vk-row' })
  private readonly notesList = make('ol', { class: 'vk-notes' })
  private readonly partsList = make('ul', { class: 'vk-parts' })

  private readonly description: ViewerDescription
  private readonly files: ViewerFiles

  constructor(container: HTMLElement, description: ViewerDescription, files: ViewerFiles, keysFrom: Document | null) {
    this.description = description
    this.files = files
    this.subjects = description.subjects.map((subject) => ({
      description: subject,
      versions: subject.versions.map((version) => ({ description: version, subject, model: null, pictures: new Map(), opening: null, problem: null })),
    }))
    if (this.subjects.length === 0 || this.subjects.some((subject) => subject.versions.length === 0)) {
      throw new Error('A viewer needs at least one subject, and each subject at least one version.')
    }
    const start = description.start ?? {}
    const everyVersion = this.subjects.flatMap((subject) => subject.versions)
    this.subjectIndex = Math.max(0, this.subjects.findIndex((subject) => subject.description.name === start.subject))
    this.settings.look = start.look ?? 'painted'
    this.settings.lighting = start.lighting ?? 'soft'
    // A drawing has no perspective, so a model beside one is seen without it too.
    this.settings.lens = start.lens ?? (everyVersion.some((version) => version.description.picture || version.description.pictures) ? 'flat' : 'perspective')
    this.background = start.background ?? BACKGROUNDS[0]!.value
    this.layout = start.layout ?? 'side-by-side'
    this.root = make('div', { class: 'vk-root', tabindex: -1, 'data-viewer-state': 'opening' })
    this.drawerOpen = false
    container.replaceChildren(this.root)
    this.api = this.makeApi()
    this.build()
    this.listen(keysFrom ?? this.root)
    this.ready = this.open(start.versions, start.view).then(
      () => {
        if (start.clip !== undefined) this.setClip(start.clip)
        if (start.play) this.setPlaying(true)
        this.sync()
        this.root.dataset.viewerState = 'ready'
      },
      (error: unknown) => {
        this.root.dataset.viewerState = 'failed'
        this.root.dataset.viewerProblem = error instanceof Error ? error.message : String(error)
        throw error
      },
    )
    // Whoever mounted it may not be waiting; the problem is on screen either way.
    this.ready.catch(() => {})
  }

  private has(feature: FeatureName): boolean {
    return this.description.features?.[feature] ?? true
  }

  private get subject() {
    return this.subjects[this.subjectIndex]!
  }

  private get stacked(): boolean {
    return this.layout !== 'side-by-side' && this.shown.length >= 2
  }

  /** The models on screen that have been opened. */
  private get models(): LoadedModel[] {
    return this.shown.flatMap((version) => (version.model ? [version.model] : []))
  }

  private nameOf(version: Version): string {
    return this.blindOrder ? `Version ${letter(this.blindOrder.indexOf(version))}` : version.description.name
  }

  subjectChoices(): { subject: string; views: string[] }[] {
    return this.subjects.map(({ description }) => ({
      subject: description.name,
      views: (this.viewsWritten(description) ?? this.viewList).map((view) => view.name),
    }))
  }

  private viewsWritten(subject: SubjectDescription): readonly ViewDescription[] | null {
    const own = subject.views ?? this.description.views
    return own?.length ? own : null
  }

  private get viewList(): readonly ViewDescription[] {
    const own = this.viewsWritten(this.subject.description)
    if (own) return own
    const headed = this.models.find((model) => this.stage.headBone(model))
    return headed ? [...STANDARD_VIEWS, ...HEAD_VIEWS] : STANDARD_VIEWS
  }

  // ── Opening files ──────────────────────────────────────────────────────────────────

  private async open(versionNames?: readonly string[], viewName?: string) {
    const named = versionNames && this.subject.versions.filter((version) => versionNames.includes(version.description.name))
    this.shown = named?.length ? named : [...this.subject.versions]
    this.view = ''
    this.layPanes()
    this.sync()
    const opened = await Promise.allSettled(this.shown.map((version) => this.openVersion(version)))
    if (this.disposed) return
    this.pickView(viewName ?? this.firstView(), false)
    this.sync()
    const failure = opened.find((result) => result.status === 'rejected')
    if (failure) throw failure.reason
    await this.nextDrawing()
  }

  /** The first view the page names. Where it names none, a wide, flat thing such as a
   *  piece of ground opens from above: from the front it is a line. */
  private firstView(): string {
    const { min, max } = this.box()
    const across = Math.max(max[0] - min[0], max[2] - min[2])
    const flat = max[1] - min[1] < across / 5
    return flat && this.viewList === STANDARD_VIEWS ? 'High ¾' : this.viewList[0]!.name
  }

  private openVersion(version: Version): Promise<void> {
    version.opening ??= (async () => {
      const { model, picture, pictures } = version.description
      try {
        if (model) {
          version.model = await this.stage.load(await this.files(model))
          for (const callback of this.modelCallbacks) callback(version.model, version.description, version.subject)
        }
        await Promise.all([...new Set([picture, ...Object.values(pictures ?? {})])].map(async (name) => {
          if (name) version.pictures.set(name, await loadPicture(await this.files(name), name))
        }))
        if (!model && !picture && !pictures) throw new Error(`${version.description.name} names no model and no picture.`)
      } catch (error) {
        version.problem = error instanceof Error ? error.message : String(error)
        this.invalidate()
        throw new Error(`${version.description.name}: ${version.problem}`)
      }
      this.invalidate()
    })()
    return version.opening
  }

  async refresh(): Promise<void> {
    await Promise.allSettled(this.shown.map(async (version) => {
      const { model: name } = version.description
      if (!name) return
      const previous = version.model
      try {
        const next = await this.stage.load(await this.files(name))
        if (this.disposed) return
        const hidden = new Set(previous?.parts.filter((part) => part.hidden).map((part) => part.name))
        for (const part of next.parts) part.hidden = hidden.has(part.name)
        for (const [shape, value] of previous?.shapeValues ?? []) if (next.shapes.has(shape)) next.shapeValues.set(shape, value)
        version.model = next
        version.problem = null
        // These name triangles of the model that is gone.
        this.pins = this.pins.filter((pin) => pin.version !== version || pin.place.kind === 'picture')
        this.notesList.replaceChildren()
        if (this.measured?.version === version) this.measured = null
        this.settings.selected = null
        if (previous) this.stage.disposeModel(previous)
        for (const callback of this.modelCallbacks) callback(next, version.description, version.subject)
      } catch (error) {
        version.problem = error instanceof Error ? error.message : String(error)
      }
    }))
    this.drawnParts = ''
    this.sync()
  }

  /** What a version shows at the current view: its picture for that view, else its model,
   *  else the picture it shows everywhere. */
  private contentOf(version: Version): Content | null {
    const single = version.description.pictures?.[this.view]
    const picture = version.pictures.get(single ?? '')
    if (picture) return { kind: 'picture', picture }
    if (version.model) return { kind: 'model', model: version.model }
    const fallback = version.pictures.get(version.description.picture ?? Object.values(version.description.pictures ?? {})[0] ?? '')
    if (!fallback) return null
    const { crops } = version.description
    return this.stacked && crops && !crops[this.view] ? { kind: 'not drawn' } : { kind: 'picture', picture: fallback }
  }

  // ── The camera ─────────────────────────────────────────────────────────────────────

  private paneSize(): { width: number; height: number } {
    const box = this.panes[0]?.element.getBoundingClientRect()
    return { width: Math.max(1, box?.width ?? 1), height: Math.max(1, box?.height ?? 1) }
  }

  private box(): Box {
    return boxAround(this.models.map((model) => model.box)) ?? { min: [-0.5, 0, -0.5], max: [0.5, 1, 0.5] }
  }

  private rigFor(view: ViewDescription): Rig {
    const { width, height } = this.paneSize()
    const aspect = width / height
    const yaw = view.yaw ?? 0
    const pitch = view.pitch ?? 0
    let box = this.box()
    if (view.part !== undefined) {
      for (const model of this.models) {
        const parts = this.partsNamed(model, view.part)
        const bone = parts.length ? null : this.stage.bonePosition(model, view.part)
        if (!parts.length && !bone) continue
        box = parts.length ? this.stage.boxOf(model, parts) : this.boxRound(bone!, 0.14)
        break
      }
    } else if (HEAD_VIEWS.includes(view)) {
      const model = this.models.find((candidate) => this.stage.headBone(candidate))
      if (model) {
        const bone = this.stage.headBone(model)!
        const top = model.box.max[1]
        box = this.boxRound([bone[0], (bone[1] + top) / 2, bone[2]], Math.max(0.03, (top - bone[1]) / (model.box.max[1] - model.box.min[1])) * 0.75)
      }
    }
    const framed = framing(box, yaw, pitch, aspect)
    return {
      ...framed,
      target: view.target ?? framed.target,
      // A pane narrower than the view was made for shows more height, to keep the width.
      size: view.size ? view.size * Math.max(1, 0.62 / aspect) : framed.size,
    }
  }

  /** A cube round a point, `share` of the model's height each way. */
  private boxRound(center: Vector, share: number): Box {
    const box = this.box()
    const reach = (box.max[1] - box.min[1]) * share
    return { min: [center[0] - reach, center[1] - reach, center[2] - reach], max: [center[0] + reach, center[1] + reach, center[2] + reach] }
  }

  private pickView(name: string, gliding = true) {
    const view = this.viewList.find((candidate) => candidate.name === name) ?? this.viewList[0]!
    this.view = view.name
    this.base = this.rigFor(view)
    this.moveTo(this.base, gliding)
  }

  private moveTo(rig: Rig, gliding = true) {
    const still = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    this.glide = gliding && !still && this.lastDrawn > 0 ? { from: this.rig, to: rig, start: performance.now() } : null
    if (!this.glide) this.rig = rig
    this.sync()
  }

  /** A change made by hand, which stops any glide where it is. */
  private steer(change: (rig: Rig, paneHeight: number) => Rig) {
    this.glide = null
    this.rig = change(this.rig, this.paneSize().height)
    this.sync()
  }

  // ── Drawing ────────────────────────────────────────────────────────────────────────

  private invalidate = () => {
    if (!this.frame && !this.disposed) this.frame = requestAnimationFrame(this.drawFrame)
  }

  private nextDrawing(): Promise<void> {
    return new Promise((resolve) => {
      this.drawn.push(resolve)
      this.invalidate()
    })
  }

  private drawFrame = (now: number) => {
    this.frame = 0
    const seconds = this.lastDrawn ? Math.min(0.1, (now - this.lastDrawn) / 1000) : 0
    this.lastDrawn = now
    if (this.glide) {
      const along = Math.min(1, (performance.now() - this.glide.start) / 260)
      const { from, to } = this.glide
      if (along === 1) this.glide = null
      this.rig = along === 1 ? to : rigBetween(from, to, 1 - (1 - along) ** 3)
    }
    if (this.turning) this.rig = turnByDegrees(this.rig, seconds * 26, 0)
    this.padStep?.(seconds)
    if (this.playing && this.clip !== null) {
      const duration = Math.max(0.001, ...this.models.map((model) => model.clips.get(this.clip!)?.duration ?? 0))
      this.phase = (this.phase + (seconds * this.speed) / duration) % 1
    }
    for (const callback of this.frameCallbacks) callback(seconds)
    for (const [index, pane] of this.panes.entries()) this.drawPane(pane, index)
    this.drawCompass()
    this.syncWhileMoving()
    for (const resolve of this.drawn.splice(0)) resolve()
    if (this.glide || this.turning || this.padStep || this.keptMoving || (this.playing && this.clip !== null)) this.invalidate()
    else this.lastDrawn = now
  }

  private drawPane(pane: Pane, index: number) {
    const { version, canvas, context, element } = pane
    const width = element.clientWidth
    const height = element.clientHeight
    if (!width || !height) return
    const columns = this.stacked ? 1 : Math.max(1, Math.round(this.stageElement.clientWidth / width))
    const density = Math.min(window.devicePixelRatio || 1, 2, PIXELS_ACROSS / (width * columns))
    const pixelsWide = Math.max(2, Math.round(width * density))
    const pixelsHigh = Math.max(2, Math.round(height * density))
    if (canvas.width !== pixelsWide || canvas.height !== pixelsHigh) {
      canvas.width = pixelsWide
      canvas.height = pixelsHigh
    }
    const content = this.contentOf(version)
    pane.message.textContent = version.problem ? `Could not open ${this.nameOf(version)}: ${version.problem}` : content ? '' : `Opening ${this.nameOf(version)}…`
    pane.element.dataset.drawn = String(content?.kind !== 'not drawn')
    pane.message.dataset.problem = String(Boolean(version.problem))
    context.setTransform(1, 0, 0, 1, 0, 0)
    context.clearRect(0, 0, pixelsWide, pixelsHigh)
    // The first version is on top, so its own background would hide the one below.
    const traced = this.layout === 'outline' && this.stacked && index === 1
    if (!traced && content?.kind !== 'not drawn') {
      context.fillStyle = this.background
      context.fillRect(0, 0, pixelsWide, pixelsHigh)
    }
    if (content?.kind === 'model') {
      this.stage.pose(content.model, content.model.clips.has(this.clip ?? '') ? this.clip : null, this.phase)
      context.drawImage(this.stage.draw(content.model, this.rig, pixelsWide, pixelsHigh, this.settings), 0, 0)
    } else if (content?.kind === 'picture') {
      this.drawPicture(context, version, content.picture, pixelsWide, pixelsHigh, traced)
    }
    if (traced && content) {
      const placed = content.kind === 'picture' ? this.picturePlacement(version, content.picture, pixelsWide, pixelsHigh) : null
      keepOutline(canvas, context, OUTLINE_COLOR, Math.max(1.5, 2 * density), placed && {
        left: placed.left, top: placed.top, width: placed.crop[2] * placed.scale, height: placed.crop[3] * placed.scale,
      })
    }
    this.drawMarks(pane, width, height)
  }

  /** The crop of a picture and where it goes on a pane of this size. */
  private picturePlacement(version: Version, picture: LoadedPicture, width: number, height: number) {
    const single = version.description.pictures?.[this.view]
    const crop = single ? undefined : version.description.crops?.[this.view]
    const [cropX, cropY, cropWidth, cropHeight] = crop ?? [0, 0, picture.width, picture.height]
    const view = this.viewList.find((candidate) => candidate.name === this.view)
    const shift = pictureShift(this.rig, this.base, height)
    // A crop spans its view's own height, so it lands on the model at the same scale. A
    // picture with nothing to line up with is fitted whole.
    const fitted = crop && view?.size
      ? (height * (view.size / this.base.size)) / cropHeight
      : Math.min(width / cropWidth, height / cropHeight) * (crop ? 1 : 0.96)
    const scale = fitted * shift.scale
    return {
      crop: [cropX, cropY, cropWidth, cropHeight] as const,
      scale,
      left: width / 2 + shift.x - (cropWidth * scale) / 2,
      top: height / 2 + shift.y - (cropHeight * scale) / 2,
    }
  }

  private drawPicture(context: CanvasRenderingContext2D, version: Version, picture: LoadedPicture, width: number, height: number, traced: boolean) {
    const { crop: [x, y, cropWidth, cropHeight], scale, left, top } = this.picturePlacement(version, picture, width, height)
    context.imageSmoothingQuality = 'high'
    if (traced) {
      const figure = figureOf(picture)
      const ratio = figure.width / picture.width
      context.drawImage(figure, x * ratio, y * ratio, cropWidth * ratio, cropHeight * ratio, left, top, cropWidth * scale, cropHeight * scale)
    } else {
      context.drawImage(picture.image, x, y, cropWidth, cropHeight, left, top, cropWidth * scale, cropHeight * scale)
    }
  }

  /** Where a pin or a measured point is on a pane, in its pixels, and whether it is on the
   *  far side of the model. */
  private placeOnPane(version: Version, place: Place, width: number, height: number): { x: number; y: number; behind: boolean } | null {
    const content = this.contentOf(version)
    if (place.kind === 'picture') {
      if (content?.kind !== 'picture') return null
      const { crop, scale, left, top } = this.picturePlacement(version, content.picture, width, height)
      return { x: left + (place.x - crop[0]) * scale, y: top + (place.y - crop[1]) * scale, behind: false }
    }
    if (content?.kind !== 'model') return null
    const world = this.stage.worldPosition(place.point)
    const { x, y } = this.stage.project(world, this.rig, width / height, this.settings.lens)
    const middle = content.model.box
    const center: Vector = [(middle.min[0] + middle.max[0]) / 2, world[1], (middle.min[2] + middle.max[2]) / 2]
    const outward = subtract(world, center)
    return { x: ((x + 1) / 2) * width, y: ((1 - y) / 2) * height, behind: dot(outward, screenAxes(this.rig).toCamera) < -0.15 * Math.hypot(...outward) }
  }

  private drawMarks(pane: Pane, width: number, height: number) {
    // One button for each note, kept from frame to frame so a press on a moving pin lands.
    while (pane.pins.childElementCount > this.pins.length) pane.pins.lastElementChild!.remove()
    while (pane.pins.childElementCount < this.pins.length) {
      const index = pane.pins.childElementCount
      const button = make('button', { type: 'button', class: 'vk-pin' }, String(index + 1))
      button.addEventListener('click', () => this.focusNote(index))
      pane.pins.append(button)
    }
    for (const [index, pin] of this.pins.entries()) {
      const button = pane.pins.children[index] as HTMLButtonElement
      const elsewhere = pin.version !== pane.version || (pin.place.kind === 'picture' && pin.view !== this.view)
      const at = elsewhere ? null : this.placeOnPane(pane.version, pin.place, width, height)
      button.hidden = !at
      if (!at) continue
      button.title = pin.text || `Note ${index + 1}`
      button.dataset.behind = String(at.behind)
      button.style.left = `${at.x}px`
      button.style.top = `${at.y}px`
    }
    pane.overlay.replaceChildren()
    const measure = this.measured
    if (measure?.version !== pane.version) return
    const places = measure.points.map((point) => this.placeOnPane(pane.version, { kind: 'surface', point }, width, height)!)
    const svg = (tag: string, attributes: Record<string, string | number>) => {
      const element = document.createElementNS('http://www.w3.org/2000/svg', tag)
      for (const [name, value] of Object.entries(attributes)) element.setAttribute(name, String(value))
      pane.overlay.append(element)
      return element
    }
    const [a, b] = places
    if (a && b) {
      svg('line', { x1: a.x, y1: a.y, x2: b.x, y2: b.y, stroke: '#fff', 'stroke-width': 5, 'stroke-linecap': 'round' })
      svg('line', { x1: a.x, y1: a.y, x2: b.x, y2: b.y, stroke: '#d6432b', 'stroke-width': 2.5, 'stroke-linecap': 'round' })
    }
    for (const place of places) svg('circle', { cx: place.x, cy: place.y, r: 5, fill: '#d6432b', stroke: '#fff', 'stroke-width': 2 })
    const distance = this.measuredDistance()
    if (a && b && distance !== null) {
      svg('text', {
        x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 - 11, 'text-anchor': 'middle', fill: '#8e2411', stroke: '#fff', 'stroke-width': 5,
        'paint-order': 'stroke', style: 'font:800 15px system-ui,sans-serif',
      }).textContent = this.length(distance)
    }
  }

  private measuredDistance(): number | null {
    const [a, b] = this.measured?.points ?? []
    return a && b ? Math.hypot(...subtract(this.stage.worldPosition(a), this.stage.worldPosition(b))) : null
  }

  private length(value: number): string {
    const unit = this.description.unit ?? 'm'
    if (unit === 'm' && Math.abs(value) < 1) return `${round(value * 100, 1)} cm`
    return `${round(value, 2)} ${unit}`
  }

  // ── Snapshots ──────────────────────────────────────────────────────────────────────

  async snapshot(): Promise<Blob> {
    this.glide = null
    await this.nextDrawing()
    const whole = this.stageElement.getBoundingClientRect()
    const density = this.panes[0]!.canvas.width / Math.max(1, this.panes[0]!.element.clientWidth)
    const canvas = document.createElement('canvas')
    canvas.width = Math.round(whole.width * density)
    canvas.height = Math.round(whole.height * density)
    const context = canvas.getContext('2d')!
    context.scale(density, density)
    context.fillStyle = this.layout === 'difference' && this.stacked ? '#000' : this.background
    context.fillRect(0, 0, whole.width, whole.height)
    for (const [index, pane] of this.panes.entries()) {
      const box = pane.element.getBoundingClientRect()
      const left = box.left - whole.left
      const top = box.top - whole.top
      context.save()
      if (this.stacked && index === 1) {
        if (this.layout === 'flicker' && !this.flickerOn) { context.restore(); continue }
        if (this.layout === 'overlay') context.globalAlpha = this.opacity
        if (this.layout === 'difference') context.globalCompositeOperation = 'difference'
        if (this.layout === 'slide') {
          context.beginPath()
          context.rect(0, 0, whole.width * this.split, whole.height)
          context.clip()
        }
      }
      context.drawImage(pane.canvas, left, top, box.width, box.height)
      context.restore()
      this.drawMarksOnSnapshot(context, pane, left, top, box.width, box.height)
    }
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'))
    if (!blob) throw new Error('This browser could not write the picture.')
    return blob
  }

  private drawMarksOnSnapshot(context: CanvasRenderingContext2D, pane: Pane, left: number, top: number, width: number, height: number) {
    context.save()
    context.translate(left, top)
    context.textBaseline = 'middle'
    const words = this.labelOf(pane.version)
    context.font = '680 13px system-ui, sans-serif'
    const wide = context.measureText(words).width + 18
    const labelLeft = pane.element.dataset.side === 'right' ? width - wide - 10 : 10
    context.fillStyle = 'rgb(255 253 247 / 90%)'
    context.fillRect(labelLeft, height - 34, wide, 24)
    context.fillStyle = '#17302f'
    context.fillText(words, labelLeft + 9, height - 21.5)
    const measure = this.measured
    if (measure?.version === pane.version) {
      const [a, b] = measure.points.map((point) => this.placeOnPane(pane.version, { kind: 'surface', point }, width, height)!)
      const distance = this.measuredDistance()
      if (a && b && distance !== null) {
        for (const [color, line] of [['#fff', 5], ['#d6432b', 2.5]] as const) {
          context.strokeStyle = color
          context.lineWidth = line
          context.beginPath()
          context.moveTo(a.x, a.y)
          context.lineTo(b.x, b.y)
          context.stroke()
        }
        context.font = '800 15px system-ui, sans-serif'
        context.textAlign = 'center'
        context.strokeStyle = '#fff'
        context.strokeText(this.length(distance), (a.x + b.x) / 2, (a.y + b.y) / 2 - 14)
        context.fillStyle = '#8e2411'
        context.fillText(this.length(distance), (a.x + b.x) / 2, (a.y + b.y) / 2 - 14)
      }
    }
    context.textAlign = 'center'
    context.font = '800 14px system-ui, sans-serif'
    for (const [index, pin] of this.pins.entries()) {
      if (pin.version !== pane.version || (pin.place.kind === 'picture' && pin.view !== this.view)) continue
      const at = this.placeOnPane(pane.version, pin.place, width, height)
      if (!at) continue
      context.beginPath()
      context.arc(at.x, at.y, 13, 0, Math.PI * 2)
      context.fillStyle = '#d6432b'
      context.fill()
      context.strokeStyle = '#fff'
      context.lineWidth = 2
      context.stroke()
      context.fillStyle = '#fff'
      context.fillText(String(index + 1), at.x, at.y + 0.5)
    }
    context.restore()
  }

  describeShowing(): string {
    const { yaw, pitch, target, size } = this.rig
    const names = this.shown.map((version) => this.nameOf(version)).join(' / ')
    const facts = [
      `yaw ${round(yaw, 1)}°, pitch ${round(pitch, 1)}°, looking at (${target.map((value) => round(value)).join(', ')}), height shown ${round(size)}`,
      LOOKS.find((look) => look.value === this.settings.look)!.label,
      ...(this.stacked ? [LAYOUTS.find((layout) => layout.value === this.layout)!.label] : []),
      ...(this.clip === null ? [] : [`${this.clip} at ${Math.round(this.phase * 100)}%`]),
      ...(this.settings.cut ? [`cut across ${this.settings.cut.axis} at ${Math.round(this.settings.cut.at * 100)}%`] : []),
    ]
    const title = this.subjects.length > 1 ? `${this.subject.description.name}: ${names}` : names
    const lines = [`Showing ${title}, view ${this.view} (${facts.join('; ')}).`]
    const hidden = [...new Set(this.models.flatMap((model) => model.parts.filter((part) => part.hidden).map((part) => part.name)))]
    if (hidden.length) lines.push(`Hidden parts: ${hidden.map((name) => `\`${name}\``).join(', ')}.`)
    const distance = this.measuredDistance()
    if (distance !== null) lines.push(`Measured ${this.length(distance)} between \`${this.measured!.points[0]!.part.name}\` and \`${this.measured!.points[1]!.part.name}\`.`)
    if (this.pins.length) {
      lines.push('Pins on the model:')
      for (const [index, pin] of this.pins.entries()) {
        const where = pin.place.kind === 'picture'
          ? `on the picture at (${round(pin.place.x, 0)}, ${round(pin.place.y, 0)}) px`
          : `on part \`${pin.place.point.part.name}\` at (${this.stage.worldPosition(pin.place.point).map((value) => round(value)).join(', ')})`
        lines.push(`${index + 1}. ${pin.text.trim().replace(/\s*\n\s*/g, ' ') || '(no words)'} [${this.nameOf(pin.version)}, ${where}]`)
      }
    }
    return lines.join('\n')
  }

  // ── Building the controls ──────────────────────────────────────────────────────────

  private button(label: string, onPress: () => void, options: { icon?: IconName; title?: string; pressed?: () => boolean; enabled?: () => boolean; shown?: () => boolean; class?: string } = {}) {
    const words = options.icon ? make('span', { class: 'vk-word' }, label) : label
    const button = make('button', { type: 'button', title: options.title ?? (options.icon ? label : undefined), class: options.class, 'aria-label': options.icon ? label : undefined })
    if (options.icon) button.append(icon(options.icon))
    button.append(words)
    button.addEventListener('click', onPress)
    const { pressed, enabled, shown } = options
    if (pressed || enabled || shown) {
      this.syncers.push(() => {
        if (pressed) button.setAttribute('aria-pressed', String(pressed()))
        if (enabled) button.disabled = !enabled()
        if (shown) button.hidden = !shown()
      })
    }
    return button
  }

  private choice<V extends string>(label: string, choices: () => readonly { value: V; label: string }[], value: () => V, onChange: (value: V) => void, shown: () => boolean = () => true) {
    const select = make('select', { 'aria-label': label, title: label })
    let drawn = ''
    this.syncers.push(() => {
      select.hidden = !shown()
      const list = choices()
      const key = JSON.stringify(list)
      if (key !== drawn) {
        drawn = key
        select.replaceChildren(...list.map((entry) => new Option(entry.label, entry.value)))
      }
      select.value = value()
    })
    select.addEventListener('change', () => onChange(select.value as V))
    return select
  }

  private slider(label: string, range: { minimum: number; maximum: number; step: number }, value: () => number, onInput: (value: number) => void) {
    const input = make('input', { type: 'range', min: range.minimum, max: range.maximum, step: range.step, 'aria-label': label })
    this.syncers.push(() => { if (document.activeElement !== input || !this.pressing) input.value = String(value()) })
    input.addEventListener('input', () => onInput(Number(input.value)))
    return input
  }

  private section(title: string, open: boolean, ...content: (Node | string)[]) {
    const details = make('details', { open }, make('summary', {}, title), ...content)
    this.drawer.append(details)
    return details
  }

  private toggle(label: string, value: () => boolean, onChange: (on: boolean) => void) {
    const box = make('input', { type: 'checkbox' })
    this.syncers.push(() => { box.checked = value() })
    box.addEventListener('change', () => onChange(box.checked))
    return make('label', { class: 'vk-check' }, box, label)
  }

  private build() {
    const { description } = this
    const heading = make('div', {},
      ...(description.eyebrow ? [make('div', { class: 'vk-eyebrow' }, description.eyebrow)] : []),
      make('h1', { class: 'vk-title' }, description.title))
    const about = make('p', { class: 'vk-about' })
    heading.append(about)
    this.syncers.push(() => {
      const note = this.subject.description.note ?? description.description ?? ''
      about.textContent = note
      about.hidden = !note
    })
    const subjects = make('div', { class: 'vk-row vk-subjects', role: 'group', 'aria-label': 'Choose what to look at' })
    if (this.subjects.length > 1) {
      for (const [index, subject] of this.subjects.entries()) {
        subjects.append(this.button(subject.description.name, () => void this.pickSubject(index), { pressed: () => this.subjectIndex === index }))
      }
    }
    const header = make('header', { class: 'vk-head' }, heading, subjects)
    // Opened inside another page, which has already said what this is.
    header.hidden = !description.title && this.subjects.length === 1
    this.root.append(header, this.buildViews(), this.stageElement, this.drawer, this.tools)
    this.buildStage()
    this.buildDrawer()
    this.buildTools()
    this.syncers.push(() => { this.drawer.hidden = !this.drawerOpen })
  }

  private buildViews() {
    const row = make('nav', { class: 'vk-views', 'aria-label': 'Views' })
    const list = make('div', { class: 'vk-view-list' })
    let drawn = ''
    if (this.has('views')) {
      this.syncers.push(() => {
        const key = `${this.subjectIndex}:${JSON.stringify(this.viewList.map((view) => view.name))}`
        if (key !== drawn) {
          drawn = key
          list.replaceChildren(...this.viewList.map((view, index) => {
            const button = make('button', { type: 'button', title: index < 9 ? `${view.name} (${index + 1})` : undefined, 'data-view': view.name }, view.name)
            button.addEventListener('click', () => this.pickView(view.name))
            return button
          }))
        }
        const settled = this.glide?.to ?? this.rig
        for (const button of list.children) {
          button.setAttribute('aria-pressed', String((button as HTMLElement).dataset.view === this.view && settled === this.base))
        }
      })
    }
    const several = () => this.subject.versions.length > 1
    const compare = make('div', { class: 'vk-row vk-compare', role: 'group', 'aria-label': 'Compare versions' })
    const versions = make('div', { class: 'vk-row', style: 'flex-wrap:nowrap' })
    let drawnVersions: unknown = null
    this.syncers.push(() => {
      const list = this.blindOrder ?? this.subject.versions
      if (drawnVersions !== list) {
        drawnVersions = list
        versions.replaceChildren(...list.map((version) => {
          const button = make('button', { type: 'button', title: 'Show or hide this version' }, this.nameOf(version))
          button.addEventListener('click', () => void this.toggleVersion(version))
          return button
        }))
      }
      ;[...versions.children].forEach((button, index) => button.setAttribute('aria-pressed', String(this.shown.includes(list[index]!))))
      versions.hidden = !several()
    })
    compare.append(versions)
    if (this.has('layouts')) {
      compare.append(
        this.choice('How to compare', () => LAYOUTS, () => this.layout, (layout) => void this.setLayout(layout), several),
        this.button('Swap', () => { this.shown = [this.shown[1]!, this.shown[0]!, ...this.shown.slice(2)]; this.layPanes(); this.sync() },
          { title: 'Swap the two versions', shown: () => this.stacked }),
      )
      const opacity = this.slider('Strength of the version on top', { minimum: 0, maximum: 1, step: 0.01 }, () => this.opacity, (value) => { this.opacity = value; this.sync() })
      this.syncers.push(() => { opacity.hidden = !(this.stacked && this.layout === 'overlay') })
      compare.append(opacity)
    }
    if (this.has('blindReview')) {
      compare.append(this.button('Blind review', () => this.toggleBlind(), { pressed: () => this.blindOrder !== null, shown: several, title: 'Shuffle the versions and hide their names' }))
    }
    row.append(list, compare)
    this.syncers.push(() => { row.hidden = !this.has('views') && !several() })
    return row
  }

  private readonly compass = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
  private readonly compassEnds = COMPASS_ENDS.map((end) => {
    const element = document.createElementNS('http://www.w3.org/2000/svg', 'g')
    element.innerHTML = `<title>${end.title}</title><line x1="0" y1="0"/><circle r="9.5"/><text>${end.label}</text>`
    element.addEventListener('click', () => this.moveTo({ ...this.rig, yaw: end.yaw ?? this.rig.yaw, pitch: end.pitch }))
    return { ...end, element }
  })

  private buildStage() {
    this.stageElement.append(this.divider, this.hint)
    if (this.has('compass')) {
      this.compass.setAttribute('class', 'vk-compass')
      this.compass.setAttribute('viewBox', '-39 -39 78 78')
      this.compass.setAttribute('role', 'group')
      this.compass.setAttribute('aria-label', 'Look from one side')
      this.stageElement.append(this.compass)
      this.compass.addEventListener('pointerdown', (event) => event.stopPropagation())
    }
    if (this.has('heightRail')) {
      const range = () => {
        const box = this.box()
        return { low: box.min[1], span: Math.max(1e-6, box.max[1] - box.min[1]) }
      }
      const rail = make('div', { class: 'vk-rail', title: 'Move up and down the model' }, this.slider('Height on the model', { minimum: 0, maximum: 1, step: 0.002 },
        () => (this.rig.target[1] - range().low) / range().span,
        (value) => this.steer((rig) => ({ ...rig, target: [rig.target[0], range().low + value * range().span, rig.target[2]] }))))
      rail.addEventListener('pointerdown', (event) => event.stopPropagation())
      this.syncers.push(() => { rail.hidden = this.models.length === 0 })
      this.stageElement.append(rail)
    }
    if (this.has('pad')) this.stageElement.append(this.buildPad())
  }

  private buildPad() {
    const pad = make('div', { class: 'vk-pad', role: 'group', 'aria-label': 'Turn, move and zoom' })
    const height = () => this.paneSize().height
    const hold = (label: string, sign: string, step: (seconds: number) => Rig) => {
      const button = make('button', { type: 'button', 'aria-label': label, title: `${label} (hold)` }, sign)
      const start = (event: PointerEvent) => {
        if (event.button !== 0) return
        button.setPointerCapture(event.pointerId)
        this.glide = null
        this.padStep = (seconds) => { this.rig = step(seconds) }
        this.rig = step(0.05)
        this.sync()
      }
      const stop = () => { this.padStep = null }
      button.addEventListener('pointerdown', start)
      button.addEventListener('lostpointercapture', stop)
      button.addEventListener('keydown', (event) => {
        if (event.key !== 'Enter' && event.key !== ' ') return
        event.preventDefault()
        event.stopPropagation()
        this.glide = null
        this.rig = step(0.12)
        this.sync()
      })
      return button
    }
    const slide = (x: number, y: number) => (seconds: number) => slideByPixels(this.rig, x * seconds * height() * 0.7, y * seconds * height() * 0.7, height())
    const zoom = (rate: number) => (seconds: number) => zoomAtPixels(this.rig, Math.exp(rate * seconds), 0, 0, height(), sizeLimitsOf(this.box()))
    const fit = make('button', { type: 'button', 'aria-label': 'Back to the whole view', title: 'Back to the whole view (0)' }, icon('reset'))
    fit.addEventListener('click', () => this.pickView(this.view))
    pad.append(
      hold('Turn left', '↺', (seconds) => turnByDegrees(this.rig, seconds * 95, 0)), hold('Move up', '▲', slide(0, -1)), hold('Turn right', '↻', (seconds) => turnByDegrees(this.rig, -seconds * 95, 0)),
      hold('Move left', '◀', slide(-1, 0)), fit, hold('Move right', '▶', slide(1, 0)),
      hold('Zoom out', '−', zoom(-1.5)), hold('Move down', '▼', slide(0, 1)), hold('Zoom in', '+', zoom(1.5)),
    )
    pad.addEventListener('pointerdown', (event) => event.stopPropagation())
    return pad
  }

  /** Moves the ends round in place: an end replaced mid-press would lose its click. */
  private drawCompass() {
    if (!this.has('compass')) return
    this.compass.toggleAttribute('hidden', this.models.length === 0)
    const { right, up, toCamera } = screenAxes(this.rig)
    const placed = this.compassEnds.map((end) => ({ ...end, depth: dot(end.axis, toCamera) })).sort((one, other) => one.depth - other.depth)
    for (const [index, { element, axis, depth }] of placed.entries()) {
      const x = (dot(axis, right) * 27).toFixed(1)
      const y = (-dot(axis, up) * 27).toFixed(1)
      const [line, circle, text] = [element.children[1]!, element.children[2]!, element.children[3]!]
      line.setAttribute('x2', x)
      line.setAttribute('y2', y)
      circle.setAttribute('cx', x)
      circle.setAttribute('cy', y)
      text.setAttribute('x', x)
      text.setAttribute('y', y)
      element.setAttribute('opacity', (0.45 + (0.55 * (depth + 1)) / 2).toFixed(2))
      // The nearest is drawn last, on top.
      if (this.compass.children[index] !== element) this.compass.insertBefore(element, this.compass.children[index] ?? null)
    }
  }

  private clipNames(): string[] {
    return [...new Set(this.models.flatMap((model) => [...model.clips.keys()]))]
  }

  private buildTools() {
    const hasModel = () => this.models.length > 0
    const drag = make('div', { class: 'vk-joined', role: 'group', 'aria-label': 'What a drag does' },
      this.button('Turn', () => { this.dragMode = 'turn'; this.sync() }, { icon: 'turn', pressed: () => this.dragMode === 'turn', title: 'A drag turns the model' }),
      this.button('Move', () => { this.dragMode = 'move'; this.sync() }, { icon: 'move', pressed: () => this.dragMode === 'move', title: 'A drag moves it up, down and sideways' }))
    this.tools.append(drag)
    if (this.has('looks')) {
      this.tools.append(this.choice('Look', () => LOOKS, () => this.settings.look, (look) => { this.settings.look = look; this.sync() }, hasModel))
    }
    if (this.has('motion')) {
      const motion = make('div', { class: 'vk-row vk-motion' })
      motion.append(
        this.choice('Pose or animation', () => [{ value: '', label: 'As built' }, ...this.clipNames().map((name) => ({ value: name, label: name }))], () => this.clip ?? '',
          (name) => { this.setClip(name || null); this.setPlaying(Boolean(name)) }),
      )
      const play = this.button('Play', () => this.setPlaying(!this.playing), { icon: 'play', title: 'Play or pause (Space)' })
      const word = play.querySelector('.vk-word')!
      const scrub = this.slider('Point in the animation', { minimum: 0, maximum: 1, step: 0.001 }, () => this.phase, (value) => { this.playing = false; this.phase = value; this.sync() })
      const speed = this.choice('Speed', () => ['0.25', '0.5', '1', '1.5'].map((value) => ({ value, label: `${value}×` })), () => String(this.speed), (value) => { this.speed = Number(value); this.sync() }, () => this.clip !== null)
      speed.className = 'vk-wide'
      motion.append(play, scrub, speed)
      this.syncers.push(() => {
        motion.hidden = this.clipNames().length === 0
        motion.classList.toggle('vk-grow', this.clip !== null)
        play.firstElementChild!.replaceWith(icon(this.playing ? 'pause' : 'play'))
        word.textContent = this.playing ? 'Pause' : 'Play'
        play.setAttribute('aria-label', this.playing ? 'Pause' : 'Play')
        scrub.hidden = this.clip === null
      })
      this.tools.append(motion)
    }
    if (this.has('autoTurn')) this.tools.append(this.button('Spin', () => { this.turning = !this.turning; this.sync() }, { pressed: () => this.turning, shown: hasModel, title: 'Turn slowly by itself', class: 'vk-wide' }))
    if (this.has('notes')) this.tools.append(this.button('Note', () => this.setTool('note'), { icon: 'note', pressed: () => this.tool === 'note', title: 'Press a spot to pin a note to it (N)' }))
    if (this.has('measure')) this.tools.append(this.button('Measure', () => this.setTool('measure'), { icon: 'measure', pressed: () => this.tool === 'measure', shown: hasModel, title: 'Press two spots to measure between them (M)' }))
    this.tools.append(this.extras)
    const end = make('div', { class: 'vk-row vk-end' })
    end.append(this.button('Panel', () => { this.drawerOpen = !this.drawerOpen; this.sync() }, { icon: 'panel', pressed: () => this.drawerOpen, title: 'Parts, light, cut and more' }))
    if (this.has('savePicture')) end.append(this.button('Save picture', () => void this.savePicture(), { icon: 'save', class: 'vk-save' }))
    end.append(this.button('Mark up', () => void this.markUp(), { icon: 'markUp', class: 'vk-primary', shown: () => this.host !== null, title: 'Draw on this view and add notes' }))
    this.tools.append(end)
  }

  private buildDrawer() {
    if (this.has('notes')) {
      const hint = make('p', {}, 'Pick Note below and press a spot. Notes go with the picture you attach.')
      this.section('Notes', true, hint, this.notesList)
      this.syncers.push(() => { hint.hidden = this.pins.length > 0 })
    }
    if (this.has('parts')) {
      const all = this.button('Show all', () => { for (const model of this.models) for (const part of model.parts) part.hidden = false; this.settings.selected = null; this.sync() })
      const groups = make('div', { class: 'vk-row' })
      for (const [name, patterns] of Object.entries(this.description.parts ?? {})) {
        const members = () => this.models.flatMap((model) => model.parts.filter((part) => patterns.some((pattern) => matchesPartName(pattern, part.name))))
        groups.append(this.button(name, () => {
          const hide = members().some((part) => !part.hidden)
          for (const part of members()) part.hidden = hide
          this.sync()
        }, { pressed: () => members().some((part) => !part.hidden), shown: () => members().length > 0, title: `Show or hide ${name}` }))
      }
      const section = this.section('Parts', true, groups, make('p', {}, 'Press the model to find a part.'), make('div', { class: 'vk-row' }, all), this.partsList)
      this.syncers.push(() => { section.hidden = this.models.length === 0 }, () => this.syncParts())
    }
    if (this.has('lighting') || this.has('background') || this.has('lens') || this.has('meshLines') || this.has('bones')) {
      const content: Node[] = []
      if (this.has('lighting')) {
        content.push(
          make('label', {}, 'Light', this.choice<Lighting>('Light', () => LIGHTINGS, () => this.settings.lighting, (value) => { this.settings.lighting = value; this.sync() })),
          make('label', {}, 'Light angle', this.slider('Light angle', { minimum: -180, maximum: 180, step: 1 }, () => this.settings.lightAngle, (value) => { this.settings.lightAngle = value; this.sync() })),
          make('label', {}, 'Brightness', this.slider('Brightness', { minimum: 0.2, maximum: 2, step: 0.01 }, () => this.settings.brightness, (value) => { this.settings.brightness = value; this.sync() })),
        )
      }
      if (this.has('background')) {
        content.push(make('label', {}, 'Behind', this.choice('Background', () => BACKGROUNDS.some((entry) => entry.value === this.background) ? BACKGROUNDS : [...BACKGROUNDS, { value: this.background, label: 'Its own' }], () => this.background, (value) => { this.background = value; this.sync() })))
      }
      if (this.has('lens')) {
        content.push(make('label', {}, 'Lens', this.choice<Lens>('Lens', () => LENSES, () => this.settings.lens, (value) => { this.settings.lens = value; this.sync() })))
      }
      if (this.has('meshLines')) content.push(this.toggle('Triangle edges', () => this.settings.meshLines, (on) => { this.settings.meshLines = on; this.sync() }))
      if (this.has('bones')) {
        const bones = this.toggle('Skeleton', () => this.settings.bones, (on) => { this.settings.bones = on; this.sync() })
        this.syncers.push(() => { bones.hidden = !this.models.some((model) => model.skeleton) })
        content.push(bones)
      }
      this.section('Light and look', true, ...content)
    }
    if (this.has('shapes')) this.buildShapes()
    if (this.has('cut')) {
      const setCut = (change: Partial<CutPlane>) => {
        this.settings.cut = { ...(this.settings.cut ?? { axis: 'x', at: 0.5, flipped: false }), ...change }
        this.sync()
      }
      const at = make('label', {}, 'Where', this.slider('Where to cut', { minimum: 0, maximum: 1, step: 0.002 }, () => this.settings.cut?.at ?? 0.5, (value) => setCut({ at: value })))
      const flip = this.toggle('Keep the other half', () => this.settings.cut?.flipped ?? false, (on) => setCut({ flipped: on }))
      const section = this.section('Cut open', false,
        make('label', {}, 'Across', this.choice('Cut across', () => [{ value: '', label: 'No cut' }, { value: 'x', label: 'Side to side' }, { value: 'y', label: 'Top to bottom' }, { value: 'z', label: 'Front to back' }], () => this.settings.cut?.axis ?? '',
          (axis) => { if (axis) setCut({ axis: axis as CutPlane['axis'] }); else { this.settings.cut = null; this.sync() } })), at, flip)
      this.syncers.push(() => { section.hidden = this.models.length === 0; at.hidden = flip.hidden = !this.settings.cut })
    }
    if (this.has('info') || this.has('saveModel')) this.buildInfo()
    const controls = make('dl', { class: 'vk-facts vk-controls' })
    for (const [what, how] of CONTROLS) controls.append(make('dt', {}, what), make('dd', {}, how))
    this.section('Controls', false, controls)
  }

  private buildShapes() {
    const rows = make('div')
    const section = this.section('Shapes', false, rows)
    let drawn = ''
    this.syncers.push(() => {
      const names = [...new Set(this.models.flatMap((model) => [...model.shapes.keys()]))]
      section.hidden = names.length === 0
      const key = names.join('\n')
      if (key === drawn) return
      drawn = key
      rows.replaceChildren(...names.map((name) => {
        const input = make('input', { type: 'range', min: 0, max: 1, step: 0.01, value: 0, 'aria-label': name })
        input.addEventListener('input', () => {
          for (const model of this.models) if (model.shapes.has(name)) model.shapeValues.set(name, Number(input.value))
          this.sync()
        })
        return make('label', { title: name }, name, input)
      }))
    })
  }

  private buildInfo() {
    const content = make('div')
    this.section('About the model', false, content)
    let drawn: unknown[] = []
    this.syncers.push(() => {
      const now = [this.blindOrder, ...this.shown, ...this.models]
      if (now.length === drawn.length && now.every((entry, index) => entry === drawn[index])) return
      drawn = now
      content.replaceChildren(...this.shown.flatMap((version) => {
        const { model } = version
        if (!model) return []
        const { facts, box } = model
        const count = (value: number) => Math.round(value).toLocaleString('en-US')
        const size = subtract(box.max, box.min)
        const rows: [string, string][] = [
          ['Triangles', count(facts.triangles)], ['Vertices', count(facts.vertices)], ['Parts', count(facts.parts)], ['Materials', count(facts.materials)],
          ['Textures', facts.textures.count ? `${facts.textures.count}, up to ${facts.textures.largest} px` : 'none'], ['Bones', count(facts.bones)],
          ['Height', this.length(size[1])], ['Width × depth', `${this.length(size[0])} × ${this.length(size[2])}`], ['File', `${round(facts.fileBytes / 1048576, 1)} MB`],
        ]
        const list = make('dl', { class: 'vk-facts' })
        if (this.has('info')) for (const [name, value] of rows) list.append(make('dt', {}, name), make('dd', {}, value))
        const save = make('button', { type: 'button' }, 'Save GLB')
        save.addEventListener('click', () => void this.files(version.description.model!).then((bytes) =>
          this.saveFile(new Blob([bytes as Uint8Array<ArrayBuffer>], { type: 'model/gltf-binary' }), version.description.model!.split('/').at(-1)!)))
        return [make('p', {}, make('strong', {}, this.nameOf(version))), list, ...(this.has('saveModel') && !this.blindOrder ? [make('div', { class: 'vk-row' }, save)] : [])]
      }))
    })
  }

  private drawnParts = ''

  private syncParts() {
    const names = new Map<string, ModelPart[]>()
    for (const model of this.models) for (const part of model.parts) names.set(part.name, [...(names.get(part.name) ?? []), part])
    const key = [...names.keys()].join('\n') + this.models.length
    if (key !== this.drawnParts) {
      this.drawnParts = key
      this.partsList.replaceChildren(...[...names].map(([name, parts]) => {
        const find = make('button', { type: 'button', title: name }, make('span', {}, name), make('small', {}, Math.round(parts[0]!.triangles).toLocaleString('en-US')))
        find.addEventListener('click', () => { this.settings.selected = this.settings.selected?.name === name ? null : parts[0]!; this.sync() })
        const only = make('button', { type: 'button', title: `Show only ${name}` }, 'Only')
        only.addEventListener('click', () => { for (const model of this.models) for (const part of model.parts) part.hidden = part.name !== name; this.sync() })
        const hide = make('button', { type: 'button', 'aria-label': `Show or hide ${name}` }, 'Hide')
        hide.addEventListener('click', () => { const hidden = !parts[0]!.hidden; for (const part of parts) part.hidden = hidden; this.sync() })
        return make('li', { 'data-part': name }, find, only, hide)
      }))
    }
    for (const row of this.partsList.children as HTMLCollectionOf<HTMLElement>) {
      const part = names.get(row.dataset.part!)![0]!
      row.dataset.hidden = String(part.hidden)
      row.children[0]!.setAttribute('aria-pressed', String(this.settings.selected?.name === part.name))
      row.children[2]!.textContent = part.hidden ? 'Show' : 'Hide'
    }
  }

  private partsNamed(model: LoadedModel, name: string): ModelPart[] {
    const patterns = this.description.parts?.[name] ?? [name]
    return model.parts.filter((part) => patterns.some((pattern) => matchesPartName(pattern, part.name)))
  }

  private syncNotes() {
    if (this.notesList.childElementCount === this.pins.length) return
    this.notesList.replaceChildren(...this.pins.map((pin, index) => {
      const words = make('textarea', { rows: 2, 'aria-label': `Note ${index + 1}`, placeholder: 'What about this spot?' })
      words.value = pin.text
      words.addEventListener('input', () => { pin.text = words.value })
      const remove = make('button', { type: 'button', 'aria-label': `Remove note ${index + 1}` }, '✕')
      remove.addEventListener('click', () => { this.pins = this.pins.filter((other) => other !== pin); this.notesList.replaceChildren(); this.sync() })
      return make('li', {}, make('b', {}, String(index + 1)), words, remove)
    }))
  }

  private focusNote(index: number) {
    this.drawerOpen = true
    this.sync()
    this.notesList.querySelectorAll('textarea')[index]?.focus()
  }

  /** Brings every control in line with the state, and draws. */
  private sync() {
    for (const syncer of this.syncers) syncer()
    this.syncNotes()
    this.stageElement.dataset.layout = this.layout
    this.stageElement.dataset.stacked = String(this.stacked)
    this.stageElement.dataset.tool = this.tool
    for (const [index, pane] of this.panes.entries()) {
      const words = pane.label
      const note = this.contentOf(pane.version)?.kind === 'not drawn' ? NOT_DRAWN : this.blindOrder ? undefined : pane.version.description.note
      words.replaceChildren(this.nameOf(pane.version), ...(note ? [make('small', {}, note)] : []))
      const top = this.stacked && index === 1
      pane.canvas.style.opacity = top && this.layout === 'overlay' ? String(this.opacity) : ''
      pane.element.style.clipPath = top && this.layout === 'slide' ? `inset(0 ${(1 - this.split) * 100}% 0 0)` : ''
      pane.element.style.visibility = top && this.layout === 'flicker' && !this.flickerOn ? 'hidden' : ''
      // In a slide the version on top is the one on the left.
      pane.element.dataset.side = this.stacked && (this.layout === 'slide') !== top ? 'right' : 'left'
    }
    this.divider.hidden = !(this.stacked && this.layout === 'slide')
    this.divider.style.left = `${this.split * 100}%`
    this.divider.setAttribute('aria-valuenow', String(Math.round(this.split * 100)))
    this.invalidate()
  }

  /** The few controls that follow a moving camera or a playing clip. */
  private movingSync = 0
  private syncWhileMoving() {
    if (!this.playing && !this.turning && !this.glide && !this.padStep) return
    // Ten times a second is enough for a slider, and leaves the frames to the drawing.
    const now = performance.now()
    if (now - this.movingSync < 100) return
    this.movingSync = now
    for (const syncer of this.syncers) syncer()
  }

  // ── Changing what is shown ─────────────────────────────────────────────────────────

  private layPanes() {
    const versions = this.stacked ? this.shown.slice(0, 2) : this.shown
    // The version named first is on the left or on top, and the last drawn is on top.
    const ordered = this.stacked ? [versions[1]!, versions[0]!] : versions
    for (const pane of this.panes) pane.element.remove()
    this.panes = ordered.map((version) => {
      const canvas = make('canvas')
      const overlay = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
      overlay.setAttribute('class', 'vk-overlay')
      const pins = make('div')
      const label = make('div', { class: 'vk-label' })
      const message = make('div', { class: 'vk-message', role: 'status' })
      const element = make('div', { class: 'vk-pane' }, canvas, message, overlay, pins, label)
      return { version, element, canvas, context: canvas.getContext('2d')!, overlay, pins, label, message }
    })
    this.stageElement.prepend(...this.panes.map((pane) => pane.element))
    this.arrangePanes()
  }

  /** Columns where the stage is wide, rows where it is tall: whichever leaves a pane
   *  closest to the shape of a standing figure. */
  private arrangePanes() {
    const count = this.stacked ? 1 : this.panes.length
    const { clientWidth: width, clientHeight: height } = this.stageElement
    let best = { columns: count, area: 0 }
    for (let columns = 1; columns <= count; columns++) {
      const paneWidth = width / columns
      const paneHeight = height / Math.ceil(count / columns)
      const figure = Math.min(paneWidth / 0.62, paneHeight)
      if (figure > best.area * 1.001) best = { columns, area: figure }
    }
    this.stageElement.style.gridTemplateColumns = `repeat(${best.columns}, minmax(0, 1fr))`
    this.stageElement.style.gridAutoRows = 'minmax(0, 1fr)'
  }

  private async pickSubject(index: number, viewName = this.view) {
    if (index === this.subjectIndex) return
    this.subjectIndex = index
    this.blindOrder = null
    this.settings.selected = null
    this.measured = null
    await this.open(undefined, viewName).catch(() => {})
  }

  private async toggleVersion(version: Version) {
    const order = this.blindOrder ?? this.subject.versions
    if (this.stacked) {
      // Two are compared, so a new one takes the place of the one on top.
      if (this.shown.slice(0, 2).includes(version)) return
      this.shown = [version, this.shown[1]!]
    } else if (this.shown.includes(version)) {
      if (this.shown.length === 1) return
      this.shown = this.shown.filter((other) => other !== version)
    } else {
      this.shown = order.filter((other) => other === version || this.shown.includes(other))
    }
    await this.showVersions()
  }

  private async showVersions() {
    this.layPanes()
    this.sync()
    await Promise.allSettled(this.shown.map((version) => this.openVersion(version)))
    if (this.disposed) return
    // Panes changed shape, so a view nobody has moved is framed again for the new one.
    if (this.rig === this.base) this.pickView(this.view, false)
    else this.sync()
  }

  private async setLayout(layout: Layout) {
    this.layout = layout
    if (layout !== 'side-by-side') {
      const order = this.blindOrder ?? this.subject.versions
      this.shown = this.shown.length >= 2 ? this.shown.slice(0, 2) : [this.shown[0]!, order.find((version) => version !== this.shown[0])!]
      // The first is on top. A drawing is laid over the model it was the plan for.
      if ((layout === 'outline' || layout === 'overlay') && this.shown[0]!.model && !this.shown[1]!.model) this.shown.reverse()
    } else {
      this.shown = [...(this.blindOrder ?? this.subject.versions)]
    }
    if (this.flicker) clearInterval(this.flicker)
    this.flicker = layout === 'flicker' ? setInterval(() => { this.flickerOn = !this.flickerOn; this.sync() }, 650) : null
    await this.showVersions()
  }

  private toggleBlind() {
    if (this.blindOrder) {
      this.blindOrder = null
      this.shown = this.subject.versions.filter((version) => this.shown.includes(version))
    } else {
      const order = [...this.subject.versions]
      const draws = crypto.getRandomValues(new Uint32Array(order.length))
      for (let i = order.length - 1; i > 0; i--) {
        const j = draws[i]! % (i + 1)
        ;[order[i], order[j]] = [order[j]!, order[i]!]
      }
      this.blindOrder = order
      this.shown = order.filter((version) => this.shown.includes(version))
    }
    this.layPanes()
    this.sync()
  }

  private setClip(clip: string | null) {
    this.clip = clip
    this.phase = 0
    if (clip === null) this.playing = false
    this.sync()
  }

  private setPlaying(playing: boolean) {
    if (playing && this.clip === null) this.clip = this.clipNames()[0] ?? null
    this.playing = playing && this.clip !== null
    this.lastDrawn = performance.now()
    this.sync()
  }

  private setTool(tool: 'note' | 'measure') {
    this.tool = this.tool === tool ? 'look' : tool
    if (tool === 'measure') this.measured = null
    this.sync()
  }

  async show(request: ShowRequest): Promise<void> {
    if (request.subject !== undefined) {
      const index = this.subjects.findIndex((subject) => subject.description.name === request.subject)
      if (index < 0) throw new Error(`No subject is named ${request.subject}.`)
      await this.pickSubject(index)
    }
    if (request.layout !== undefined && request.layout !== this.layout) await this.setLayout(request.layout)
    if (request.versions !== undefined) {
      const versions = request.versions.map((name) => {
        const version = this.subject.versions.find((candidate) => candidate.description.name === name)
        if (!version) throw new Error(`${this.subject.description.name} has no version named ${name}.`)
        return version
      })
      this.shown = versions
      await this.showVersions()
    }
    const failed = this.shown.find((version) => version.problem)
    if (failed) throw new Error(`${failed.description.name}: ${failed.problem}`)
    if (request.look !== undefined) this.settings.look = request.look
    if (request.meshLines !== undefined) this.settings.meshLines = request.meshLines
    if (request.clip !== undefined) this.setClip(request.clip)
    if (request.phase !== undefined) this.phase = request.phase
    if (request.view !== undefined) {
      if (!this.viewList.some((view) => view.name === request.view)) throw new Error(`No view is named ${request.view}. There are: ${this.viewList.map((view) => view.name).join(', ')}.`)
      this.pickView(request.view, false)
    }
    this.sync()
    await this.nextDrawing()
  }

  // ── Saving and sending ─────────────────────────────────────────────────────────────

  setHost(host: ViewerHost | null) {
    this.host = host
    this.root.dataset.hosted = String(host !== null)
    this.sync()
  }

  private pictureName(): string {
    const names = this.subjects.length > 1 || !this.description.title ? `${this.subject.description.name} ${this.view}` : `${this.description.title} ${this.view}`
    return `${names.replace(/[\\/:*?"<>|]+/g, ' ').trim()}.png`
  }

  private async savePicture() {
    this.saveFile(await this.snapshot(), this.pictureName())
  }

  private saveFile(blob: Blob, name: string) {
    const address = URL.createObjectURL(blob)
    const link = make('a', { href: address, download: name })
    link.click()
    setTimeout(() => URL.revokeObjectURL(address), 30_000)
  }

  private async markUp() {
    this.setPlaying(false)
    this.turning = false
    this.host?.markUp(await this.snapshot(), this.pictureName(), this.describeShowing())
  }

  private labelOf(version: Version): string {
    const name = this.subjects.length > 1 ? `${this.subject.description.name} · ${this.nameOf(version)}` : this.nameOf(version)
    return this.contentOf(version)?.kind === 'not drawn' ? `${name} (${NOT_DRAWN})` : name
  }

  // ── Hands on it ────────────────────────────────────────────────────────────────────

  private pressing = false

  private listen(keysFrom: Document | HTMLElement) {
    const stage = this.stageElement
    const pointers = new Map<number, { x: number; y: number }>()
    let pressed: { x: number; y: number; moved: boolean; pane: Pane; sliding: boolean } | null = null
    let pinch: { distance: number; x: number; y: number } | null = null
    let lastPress = { time: 0, x: 0, y: 0 }

    const paneAt = (x: number, y: number): Pane | undefined => {
      const inside = this.panes.filter((pane) => {
        const box = pane.element.getBoundingClientRect()
        return x >= box.left && x <= box.right && y >= box.top && y <= box.bottom
      })
      if (!this.stacked || this.layout !== 'slide') return inside.at(this.stacked && this.layout === 'outline' ? 0 : -1)
      const box = stage.getBoundingClientRect()
      return inside[(x - box.left) / box.width < this.split ? 1 : 0]
    }
    const pinchOf = () => {
      const [a, b] = [...pointers.values()]
      return { distance: Math.max(1, Math.hypot(a!.x - b!.x, a!.y - b!.y)), x: (a!.x + b!.x) / 2, y: (a!.y + b!.y) / 2 }
    }
    const zoomAt = (factor: number, x: number, y: number) => {
      const box = (paneAt(x, y) ?? this.panes[0]!).element.getBoundingClientRect()
      this.steer((rig, height) => zoomAtPixels(rig, factor, x - box.left - box.width / 2, y - box.top - box.height / 2, height, sizeLimitsOf(this.box())))
    }

    stage.addEventListener('pointerdown', (event) => {
      if ((event.target as Element).closest('.vk-pin,.vk-divider')) return
      const pane = paneAt(event.clientX, event.clientY)
      if (!pane) return
      this.root.focus({ preventScroll: true })
      stage.setPointerCapture(event.pointerId)
      pointers.set(event.pointerId, { x: event.clientX, y: event.clientY })
      if (pointers.size === 2) {
        pinch = pinchOf()
        if (pressed) pressed.moved = true
        return
      }
      const sliding = event.button !== 0 || event.shiftKey || (this.dragMode === 'move') || !this.contentIsModel(pane)
      pressed = { x: event.clientX, y: event.clientY, moved: false, pane, sliding }
    })
    stage.addEventListener('pointermove', (event) => {
      const previous = pointers.get(event.pointerId)
      if (!previous) return
      pointers.set(event.pointerId, { x: event.clientX, y: event.clientY })
      if (pinch && pointers.size === 2) {
        const now = pinchOf()
        const before = pinch
        pinch = now
        zoomAt(now.distance / before.distance, now.x, now.y)
        this.steer((rig, height) => slideByPixels(rig, now.x - before.x, now.y - before.y, height))
        return
      }
      if (!pressed || pointers.size !== 1 || pinch) return
      if (!pressed.moved && Math.hypot(event.clientX - pressed.x, event.clientY - pressed.y) < 5) return
      pressed.moved = true
      const dx = event.clientX - previous.x
      const dy = event.clientY - previous.y
      this.turning = false
      this.steer((rig, height) => (pressed!.sliding ? slideByPixels(rig, dx, dy, height) : turnByPixels(rig, dx, dy)))
    })
    const release = (event: PointerEvent) => {
      if (!pointers.delete(event.pointerId)) return
      if (pointers.size > 0) return
      const finished = pressed
      pressed = null
      pinch = null
      if (!finished || finished.moved || event.type === 'pointercancel' || event.button !== 0) return
      const again = event.timeStamp - lastPress.time < 340 && Math.hypot(event.clientX - lastPress.x, event.clientY - lastPress.y) < 24
      lastPress = { time: again ? 0 : event.timeStamp, x: event.clientX, y: event.clientY }
      this.press(finished.pane, event.clientX, event.clientY, again)
    }
    stage.addEventListener('pointerup', release)
    stage.addEventListener('pointercancel', release)
    stage.addEventListener('contextmenu', (event) => event.preventDefault())
    stage.addEventListener('wheel', (event) => {
      event.preventDefault()
      const delta = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY * 16 : event.deltaY
      if (event.shiftKey) {
        // Browsers turn Shift and the wheel into a sideways scroll.
        this.steer((rig, height) => slideByPixels(rig, 0, -(delta || event.deltaX) * 0.6, height))
        return
      }
      zoomAt(Math.exp(-Math.max(-60, Math.min(60, delta)) * (event.ctrlKey ? 0.01 : 0.0035)), event.clientX, event.clientY)
    }, { passive: false })

    const slideTo = (event: PointerEvent) => {
      const box = stage.getBoundingClientRect()
      this.split = Math.min(1, Math.max(0, (event.clientX - box.left) / box.width))
      this.sync()
    }
    this.divider.addEventListener('pointerdown', (event) => {
      event.stopPropagation()
      this.divider.setPointerCapture(event.pointerId)
    })
    this.divider.addEventListener('pointermove', (event) => { if (this.divider.hasPointerCapture(event.pointerId)) slideTo(event) })
    this.divider.addEventListener('keydown', (event) => {
      const to = { ArrowLeft: this.split - 0.03, ArrowRight: this.split + 0.03, Home: 0, End: 1 }[event.key]
      if (to === undefined) return
      event.preventDefault()
      event.stopPropagation()
      this.split = Math.min(1, Math.max(0, to))
      this.sync()
    })

    this.root.addEventListener('pointerdown', () => { this.pressing = true; this.hint.remove() }, true)
    const stopPressing = () => { this.pressing = false }
    window.addEventListener('pointerup', stopPressing, true)
    this.stops.push(() => window.removeEventListener('pointerup', stopPressing, true))
    const onKey = (event: Event) => this.onKey(event as KeyboardEvent)
    keysFrom.addEventListener('keydown', onKey)
    this.stops.push(() => keysFrom.removeEventListener('keydown', onKey))

    const resized = new ResizeObserver(() => {
      if (!this.panes.length) return
      const untouched = this.rig === this.base && this.view !== ''
      this.arrangePanes()
      if (untouched) this.pickView(this.view, false)
      else this.invalidate()
    })
    resized.observe(stage)
    this.stops.push(() => resized.disconnect())
  }

  private contentIsModel(pane: Pane): boolean {
    return this.contentOf(pane.version)?.kind === 'model' || (this.stacked && this.models.length > 0)
  }

  /** A press that did not drag. */
  private press(pane: Pane, clientX: number, clientY: number, again: boolean) {
    const box = pane.element.getBoundingClientRect()
    const x = clientX - box.left
    const y = clientY - box.top
    const content = this.contentOf(pane.version)
    if (this.tool === 'look' && !again && !(this.drawerOpen && this.has('parts'))) return
    let place: Place | null = null
    if (content?.kind === 'model') {
      const point = this.stage.surfaceAt(content.model, this.rig, box.width / box.height, this.settings, (x / box.width) * 2 - 1, 1 - (y / box.height) * 2)
      place = point && { kind: 'surface', point }
    } else if (content?.kind === 'picture') {
      const { crop, scale, left, top } = this.picturePlacement(pane.version, content.picture, box.width, box.height)
      place = { kind: 'picture', x: (x - left) / scale + crop[0], y: (y - top) / scale + crop[1] }
    }
    if (this.tool === 'note') {
      if (!place) return
      this.pins = [...this.pins, { version: pane.version, view: this.view, place, text: '' }]
      this.focusNote(this.pins.length - 1)
      return
    }
    if (this.tool === 'measure') {
      if (place?.kind !== 'surface') return
      const going = this.measured?.version === pane.version && this.measured.points.length === 1 ? this.measured.points : []
      this.measured = { version: pane.version, points: [...going, place.point] }
      this.sync()
      return
    }
    if (again) {
      this.settings.selected = null
      if (place?.kind === 'surface') this.moveTo({ ...this.rig, target: this.stage.worldPosition(place.point), size: Math.min(this.rig.size, this.base.size * 0.6) })
      else this.pickView(this.view)
      return
    }
    this.settings.selected = place?.kind === 'surface' && this.settings.selected !== place.point.part ? place.point.part : null
    this.sync()
    this.partsList.querySelector('[aria-pressed=true]')?.scrollIntoView({ block: 'nearest' })
  }

  private onKey(event: KeyboardEvent) {
    const target = event.target as HTMLElement
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      if (target instanceof HTMLTextAreaElement) this.root.focus({ preventScroll: true })
      else if (this.tool !== 'look') this.setTool(this.tool)
      else if (this.drawerOpen) { this.drawerOpen = false; this.sync() } else this.host?.close?.()
      return
    }
    if (target instanceof HTMLTextAreaElement || target instanceof HTMLSelectElement || target instanceof HTMLInputElement) {
      // The chat's own shortcuts underneath never see what is typed here.
      event.stopPropagation()
      return
    }
    if (event.ctrlKey || event.metaKey || event.altKey) return
    const step = this.paneSize().height * 0.06
    const limits = sizeLimitsOf(this.box())
    const view = /^[1-9]$/.test(event.key) ? this.viewList[Number(event.key) - 1] : undefined
    const keys: Record<string, () => void> = {
      ArrowLeft: () => this.steer((rig, height) => (event.shiftKey ? slideByPixels(rig, -step, 0, height) : turnByDegrees(rig, 12, 0))),
      ArrowRight: () => this.steer((rig, height) => (event.shiftKey ? slideByPixels(rig, step, 0, height) : turnByDegrees(rig, -12, 0))),
      ArrowUp: () => this.steer((rig, height) => (event.shiftKey ? turnByDegrees(rig, 0, 8) : slideByPixels(rig, 0, -step, height))),
      ArrowDown: () => this.steer((rig, height) => (event.shiftKey ? turnByDegrees(rig, 0, -8) : slideByPixels(rig, 0, step, height))),
      '+': () => this.steer((rig, height) => zoomAtPixels(rig, 1.2, 0, 0, height, limits)),
      '=': () => this.steer((rig, height) => zoomAtPixels(rig, 1.2, 0, 0, height, limits)),
      '-': () => this.steer((rig, height) => zoomAtPixels(rig, 1 / 1.2, 0, 0, height, limits)),
      '0': () => this.pickView(this.view),
      n: () => { if (this.has('notes')) this.setTool('note') },
      m: () => { if (this.has('measure')) this.setTool('measure') },
    }
    if (view) keys[event.key] = () => this.pickView(view.name)
    if (!(target instanceof HTMLButtonElement)) keys[' '] = () => { if (this.has('motion') && this.clipNames().length) this.setPlaying(!this.playing) }
    const act = keys[event.key.length === 1 ? event.key.toLowerCase() : event.key]
    if (!act) return
    event.preventDefault()
    event.stopPropagation()
    act()
  }

  // ── What a page's own script can add ───────────────────────────────────────────────

  private makeApi(): ViewerApi {
    return {
      THREE,
      onModel: (callback) => {
        this.modelCallbacks.push(callback)
        for (const subject of this.subjects) {
          for (const version of subject.versions) if (version.model) callback(version.model, version.description, subject.description)
        }
      },
      onFrame: (callback) => { this.frameCallbacks.push(callback) },
      redraw: () => this.sync(),
      keepMoving: (moving) => { this.keptMoving = moving; this.invalidate() },
      addButton: ({ label, title, pressed, onPress }) => {
        const button = this.button(label, () => { onPress(); this.sync() }, { title, pressed })
        this.extras.append(button)
        this.sync()
        return button
      },
      addSlider: ({ label, minimum = 0, maximum = 1, step = 0.01, value, onChange }) => {
        const input = make('input', { type: 'range', min: minimum, max: maximum, step, value, 'aria-label': label })
        input.addEventListener('input', () => { onChange(Number(input.value)); this.sync() })
        this.extras.append(make('label', { class: 'vk-row' }, label, input))
        return input
      },
      addSelect: ({ label, choices, value, onChange }) => {
        const select = make('select', { 'aria-label': label, title: label }, ...choices.map((choice) => new Option(choice, choice)))
        if (value !== undefined) select.value = value
        select.addEventListener('change', () => { onChange(select.value); this.sync() })
        this.extras.append(select)
        return select
      },
      addSection: (title, content) => { this.section(title, true, content) },
    }
  }

  dispose() {
    this.disposed = true
    cancelAnimationFrame(this.frame)
    if (this.flicker) clearInterval(this.flicker)
    for (const stop of this.stops) stop()
    this.stage.dispose(this.subjects.flatMap((subject) => subject.versions.flatMap((version) => (version.model ? [version.model] : []))))
    this.root.remove()
  }
}
