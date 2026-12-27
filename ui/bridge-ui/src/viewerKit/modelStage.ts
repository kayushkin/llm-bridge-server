import * as THREE from 'three'
import { GLTFLoader, type GLTF } from 'three/addons/loaders/GLTFLoader.js'
import { RoomEnvironment } from 'three/addons/environments/RoomEnvironment.js'
import { MeshoptDecoder } from 'three/addons/libs/meshopt_decoder.module.js'
import { screenAxes, type Box, type Rig, type Vector } from './cameraRig'
import type { Lens, Lighting, Look } from './viewerDescription'

/**
 * Loads the models and draws one at a time. Every pane of the viewer is drawn by this one
 * renderer and copied to the pane's own canvas, because a browser allows only a few 3D
 * contexts at once and one can hold every version's textures.
 */

export interface ModelPart {
  /** The part's own name in the file. */
  name: string
  mesh: THREE.Mesh
  painted: THREE.Material | THREE.Material[]
  triangles: number
  materialNames: string[]
  hidden: boolean
}

export interface ModelFacts {
  triangles: number
  vertices: number
  parts: number
  materials: number
  textures: { count: number; largest: number }
  bones: number
  fileBytes: number
}

export interface LoadedModel {
  root: THREE.Object3D
  parts: ModelPart[]
  box: Box
  clips: Map<string, THREE.AnimationClip>
  mixer: THREE.AnimationMixer
  playing: string | null
  /** Blend shapes by name, with every mesh that has one of that name. */
  shapes: Map<string, { mesh: THREE.Mesh; index: number }[]>
  shapeValues: Map<string, number>
  skeleton: THREE.SkeletonHelper | null
  facts: ModelFacts
}

/** Where a press landed. The corner weights let a pin follow the surface as it moves. */
export interface SurfacePoint {
  part: ModelPart
  corners: readonly [number, number, number]
  weights: Vector
}

export interface CutPlane {
  axis: 'x' | 'y' | 'z'
  /** Where along the model's box, 0 to 1. */
  at: number
  flipped: boolean
}

export interface DrawSettings {
  look: Look
  meshLines: boolean
  lighting: Lighting
  /** Degrees the light is turned about the model. */
  lightAngle: number
  brightness: number
  lens: Lens
  bones: boolean
  cut: CutPlane | null
  selected: ModelPart | null
}

const FIELD_OF_VIEW = 26
const vectorOf = (v: THREE.Vector3): Vector => [v.x, v.y, v.z]

/** A part is a node that draws a mesh. A mesh in several materials is several parts, each
 *  named after its material as well. `bridge-viewer describe` names them the same way
 *  (cmd/bridge-viewer/model.go). */
function partName(gltf: GLTF, mesh: THREE.Mesh, number: number): string {
  const place = gltf.parser.associations.get(mesh)
  const written = place?.meshes === undefined ? undefined : (gltf.parser.json.meshes[place.meshes] as { name?: string; primitives: unknown[] })
  // The loader makes `name` safe for animation paths and keeps the original in userData.
  if (!written || written.primitives.length === 1) return String(mesh.userData.name || written?.name || `Part ${number}`)
  const material = Array.isArray(mesh.material) ? mesh.material[0] : mesh.material
  return `${mesh.parent?.userData.name || written.name || 'Part'} · ${material?.name || (place?.primitives ?? 0) + 1}`
}

/** A material for one look that still cuts out what the painted one cut out: hair and
 *  lace are flat cards whose picture's transparency gives them their shape. */
function materialFor(look: Look, painted: THREE.Material, checker: THREE.Texture): THREE.Material {
  const original = painted as THREE.MeshStandardMaterial
  const common = { side: painted.side, transparent: painted.transparent, alphaTest: painted.alphaTest, opacity: painted.opacity }
  const cutsOut = Boolean(original.map) && (painted.alphaTest > 0 || painted.transparent)
  const shapeOnly = <M extends THREE.MeshStandardMaterial | THREE.MeshNormalMaterial | THREE.MeshBasicMaterial>(material: M): M => {
    if (!cutsOut || !('map' in material)) return material
    material.map = original.map
    material.onBeforeCompile = (shader) => {
      shader.fragmentShader = shader.fragmentShader.replace('#include <map_fragment>', 'diffuseColor.a *= texture2D( map, vMapUv ).a;')
    }
    material.customProgramCacheKey = () => 'shape-only'
    return material
  }
  switch (look) {
    case 'clay':
      return shapeOnly(new THREE.MeshStandardMaterial({ ...common, color: 0xb9b6b0, roughness: 0.93, metalness: 0, normalMap: original.normalMap ?? null }))
    case 'flat':
      return new THREE.MeshBasicMaterial({ ...common, map: original.map ?? null, color: original.color ?? 0xffffff, vertexColors: painted.vertexColors })
    case 'normals':
      return new THREE.MeshNormalMaterial({ ...common, normalMap: original.normalMap ?? null })
    case 'checker':
      return new THREE.MeshStandardMaterial({ side: painted.side, map: checker, roughness: 0.9 })
    case 'see-through':
      return shapeOnly(new THREE.MeshStandardMaterial({
        side: THREE.DoubleSide, transparent: true, alphaTest: painted.alphaTest, opacity: 0.22, depthWrite: false, color: 0x5b88a5, roughness: 0.7,
      }))
    case 'painted':
      return painted
  }
}

function checkerTexture(): THREE.Texture {
  const canvas = document.createElement('canvas')
  canvas.width = canvas.height = 256
  const context = canvas.getContext('2d')!
  for (let row = 0; row < 8; row++) {
    for (let column = 0; column < 8; column++) {
      context.fillStyle = (row + column) % 2 ? `hsl(${row * 45} 55% 62%)` : '#f4f1ea'
      context.fillRect(column * 32, row * 32, 32, 32)
    }
  }
  const texture = new THREE.CanvasTexture(canvas)
  texture.wrapS = texture.wrapT = THREE.RepeatWrapping
  texture.repeat.set(4, 4)
  texture.colorSpace = THREE.SRGBColorSpace
  return texture
}

export class ModelStage {
  readonly renderer: THREE.WebGLRenderer
  readonly scene = new THREE.Scene()
  private readonly lights = new THREE.Group()
  private readonly sun = new THREE.DirectionalLight(0xfff3e4, 1.23)
  private readonly rim = new THREE.DirectionalLight(0xe8f0ff, 0.48)
  private readonly sky = new THREE.HemisphereLight(0xfff7eb, 0xe8d9e1, 2.06)
  private readonly studio: THREE.Texture
  private readonly checker = checkerTexture()
  private readonly looks = new Map<string, THREE.Material>()
  private readonly lines = new THREE.MeshBasicMaterial({
    color: 0x10202a, wireframe: true, transparent: true, opacity: 0.45, polygonOffset: true, polygonOffsetFactor: -1, polygonOffsetUnits: -1,
  })
  private readonly tint = new THREE.MeshBasicMaterial({
    color: 0xff8a1f, transparent: true, opacity: 0.42, side: THREE.DoubleSide, polygonOffset: true, polygonOffsetFactor: -2, polygonOffsetUnits: -2,
  })
  private readonly loader = new GLTFLoader().setMeshoptDecoder(MeshoptDecoder)

  constructor() {
    this.renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true, preserveDrawingBuffer: true })
    this.renderer.outputColorSpace = THREE.SRGBColorSpace
    const generator = new THREE.PMREMGenerator(this.renderer)
    this.studio = generator.fromScene(new RoomEnvironment(), 0.04).texture
    generator.dispose()
    // The soft light is the rig the model-making agents draw their contact sheets with.
    this.sun.position.set(-3, 5, 4)
    this.rim.position.set(2, 2, -3)
    this.lights.add(this.sun, this.rim)
    this.scene.add(this.lights, this.sky)
  }

  async load(bytes: Uint8Array): Promise<LoadedModel> {
    const buffer = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer
    const gltf = await this.loader.parseAsync(buffer, '')
    const root = gltf.scene
    const parts: ModelPart[] = []
    const shapes: LoadedModel['shapes'] = new Map()
    const materials = new Set<THREE.Material>()
    const textures = new Set<THREE.Texture>()
    let vertices = 0
    let bones = 0
    root.traverse((object) => {
      if ((object as THREE.Bone).isBone) bones++
      const mesh = object as THREE.Mesh
      if (!mesh.isMesh) return
      // A skinned mesh is culled by the box of its rest pose, and vanishes in others.
      mesh.frustumCulled = false
      const list = Array.isArray(mesh.material) ? mesh.material : [mesh.material]
      for (const material of list) {
        materials.add(material)
        for (const value of Object.values(material)) if (value instanceof THREE.Texture) textures.add(value)
      }
      const position = mesh.geometry.getAttribute('position')
      vertices += position.count
      parts.push({
        name: partName(gltf, mesh, parts.length + 1),
        mesh,
        painted: mesh.material,
        triangles: (mesh.geometry.index?.count ?? position.count) / 3,
        materialNames: list.map((material) => material.name).filter(Boolean),
        hidden: false,
      })
      for (const [name, index] of Object.entries(mesh.morphTargetDictionary ?? {})) {
        shapes.set(name, [...(shapes.get(name) ?? []), { mesh, index }])
      }
    })
    if (parts.length === 0) throw new Error('This file holds no meshes.')
    const clips = new Map(gltf.animations.map((clip, index) => [clip.name || `Clip ${index + 1}`, clip]))
    const model: LoadedModel = {
      root,
      parts,
      box: { min: [0, 0, 0], max: [0, 0, 0] },
      clips,
      mixer: new THREE.AnimationMixer(root),
      playing: null,
      shapes,
      shapeValues: new Map(),
      skeleton: bones > 0 ? new THREE.SkeletonHelper(root) : null,
      facts: {
        triangles: parts.reduce((sum, part) => sum + part.triangles, 0),
        vertices,
        parts: parts.length,
        materials: materials.size,
        textures: {
          count: textures.size,
          largest: [...textures].reduce((most, texture) => {
            const image = texture.image as { width?: number; height?: number } | null
            return Math.max(most, image?.width ?? 0, image?.height ?? 0)
          }, 0),
        },
        bones,
        fileBytes: bytes.length,
      },
    }
    if (model.skeleton) {
      const material = model.skeleton.material as THREE.LineBasicMaterial
      material.depthTest = false
      material.transparent = true
    }
    model.box = this.measure(model)
    return model
  }

  /** The model's real extent in its current pose. */
  measure(model: LoadedModel): Box {
    model.root.updateMatrixWorld(true)
    const box = new THREE.Box3().setFromObject(model.root, true)
    if (box.isEmpty()) throw new Error('This model has no size.')
    return { min: vectorOf(box.min), max: vectorOf(box.max) }
  }

  /** The box round some of the parts, or the place of a bone, by name. */
  boxOf(model: LoadedModel, parts: readonly ModelPart[]): Box {
    model.root.updateMatrixWorld(true)
    const box = new THREE.Box3()
    for (const part of parts) box.union(new THREE.Box3().setFromObject(part.mesh, true))
    return { min: vectorOf(box.min), max: vectorOf(box.max) }
  }

  bonePosition(model: LoadedModel, name: string): Vector | null {
    model.root.updateMatrixWorld(true)
    let found: THREE.Object3D | null = null
    model.root.traverse((object) => {
      if (!found && (object.userData.name === name || object.name === name)) found = object
    })
    return found ? vectorOf((found as THREE.Object3D).getWorldPosition(new THREE.Vector3())) : null
  }

  headBone(model: LoadedModel): Vector | null {
    let name: string | null = null
    model.root.traverse((object) => {
      if (name === null && (object as THREE.Bone).isBone && /^(.*[:_. ])?head$/i.test(object.name)) name = object.name
    })
    return name === null ? null : this.bonePosition(model, name)
  }

  /** Puts a model at a point of a clip, 0 to 1. A null clip is the pose in the file. */
  pose(model: LoadedModel, clipName: string | null, phase: number) {
    if (model.playing !== clipName) {
      model.mixer.stopAllAction()
      const clip = clipName === null ? undefined : model.clips.get(clipName)
      if (clip) model.mixer.clipAction(clip).play()
      model.playing = clip ? clipName : null
    }
    if (model.playing !== null) {
      // The very end of a looping clip is its start again.
      model.mixer.setTime(model.clips.get(model.playing)!.duration * Math.min(phase, 0.99999))
    }
    // After the mixer, so a slider wins over a clip that moves the same shape.
    for (const [name, value] of model.shapeValues) {
      for (const { mesh, index } of model.shapes.get(name) ?? []) mesh.morphTargetInfluences![index] = value
    }
  }

  camera(rig: Rig, aspect: number, lens: Lens): THREE.Camera {
    const { toCamera, up } = screenAxes(rig)
    const target = new THREE.Vector3(...rig.target)
    const half = rig.size / 2
    let camera: THREE.OrthographicCamera | THREE.PerspectiveCamera
    let distance: number
    if (lens === 'flat') {
      // Far enough back that nothing in front of the target is cut away when close in.
      distance = Math.max(rig.size * 4, 50)
      camera = new THREE.OrthographicCamera(-half * aspect, half * aspect, half, -half, distance / 1000, distance * 3)
    } else {
      distance = half / Math.tan(THREE.MathUtils.degToRad(FIELD_OF_VIEW / 2))
      camera = new THREE.PerspectiveCamera(FIELD_OF_VIEW, aspect, distance / 200, distance * 60)
    }
    camera.position.copy(target).addScaledVector(new THREE.Vector3(...toCamera), distance)
    // The rig's own up, so looking straight down still has a way up.
    camera.up.set(...up)
    camera.lookAt(target)
    camera.updateMatrixWorld(true)
    return camera
  }

  private materialOf(part: ModelPart, look: Look): THREE.Material | THREE.Material[] {
    const one = (painted: THREE.Material) => {
      if (look === 'painted') return painted
      const key = `${look}:${painted.uuid}`
      let material = this.looks.get(key)
      if (!material) this.looks.set(key, (material = materialFor(look, painted, this.checker)))
      return material
    }
    return Array.isArray(part.painted) ? part.painted.map(one) : one(part.painted)
  }

  /** Draws a model and answers the canvas it is on, which the next draw reuses. */
  draw(model: LoadedModel, rig: Rig, width: number, height: number, settings: DrawSettings): HTMLCanvasElement {
    const { renderer, scene } = this
    const canvas = renderer.domElement
    if (canvas.width !== width || canvas.height !== height) renderer.setSize(width, height, false)
    this.lights.rotation.y = THREE.MathUtils.degToRad(settings.lightAngle)
    const soft = settings.lighting === 'soft'
    this.sun.intensity = (soft ? 1.23 : 1.7) * settings.brightness
    this.rim.intensity = (soft ? 0.48 : 0.9) * settings.brightness
    this.sky.intensity = (soft ? 2.06 : 0.25) * settings.brightness
    scene.environment = soft ? null : this.studio
    scene.environmentIntensity = 0.75 * settings.brightness
    scene.environmentRotation.y = THREE.MathUtils.degToRad(settings.lightAngle)
    renderer.clippingPlanes = settings.cut ? [this.clippingPlane(model.box, settings.cut)] : []

    for (const part of model.parts) {
      part.mesh.visible = !part.hidden
      part.mesh.material = this.materialOf(part, settings.look)
    }
    if (model.skeleton) model.skeleton.visible = settings.bones
    scene.add(model.root)
    if (settings.bones && model.skeleton) scene.add(model.skeleton)
    const camera = this.camera(rig, width / height, settings.lens)
    renderer.autoClear = true
    renderer.render(scene, camera)
    renderer.autoClear = false
    if (settings.meshLines) this.drawOver(model.parts.filter((part) => !part.hidden), model, this.lines, camera)
    if (settings.selected && !settings.selected.hidden) this.drawOver([settings.selected], model, this.tint, camera)
    scene.remove(model.root)
    if (model.skeleton) scene.remove(model.skeleton)
    return canvas
  }

  private drawOver(parts: readonly ModelPart[], model: LoadedModel, material: THREE.Material, camera: THREE.Camera) {
    const kept = new Set(parts)
    for (const part of model.parts) part.mesh.visible = kept.has(part)
    const skeletonVisible = model.skeleton?.visible
    if (model.skeleton) model.skeleton.visible = false
    this.scene.overrideMaterial = material
    this.renderer.render(this.scene, camera)
    this.scene.overrideMaterial = null
    if (model.skeleton) model.skeleton.visible = skeletonVisible ?? false
    for (const part of model.parts) part.mesh.visible = !part.hidden
  }

  private clippingPlane(box: Box, cut: CutPlane): THREE.Plane {
    const axis = { x: 0, y: 1, z: 2 }[cut.axis]
    const at = box.min[axis]! + (box.max[axis]! - box.min[axis]!) * cut.at
    const normal = new THREE.Vector3().setComponent(axis, cut.flipped ? 1 : -1)
    return new THREE.Plane(normal, cut.flipped ? -at : at)
  }

  /** The surface under a point of a pane, from -1 to 1 each way with up positive. */
  surfaceAt(model: LoadedModel, rig: Rig, aspect: number, settings: DrawSettings, x: number, y: number): SurfacePoint | null {
    model.root.updateMatrixWorld(true)
    const raycaster = new THREE.Raycaster()
    raycaster.setFromCamera(new THREE.Vector2(x, y), this.camera(rig, aspect, settings.lens) as THREE.PerspectiveCamera)
    const plane = settings.cut ? this.clippingPlane(model.box, settings.cut) : null
    const byMesh = new Map(model.parts.map((part) => [part.mesh as THREE.Object3D, part]))
    const targets = model.parts.filter((part) => !part.hidden).map((part) => {
      // Kept from the pose it was first asked in, which would miss a raised arm.
      const skinned = part.mesh as THREE.SkinnedMesh
      if (skinned.isSkinnedMesh) skinned.computeBoundingSphere()
      return part.mesh
    })
    for (const hit of raycaster.intersectObjects(targets, false)) {
      if (plane && plane.distanceToPoint(hit.point) < 0) continue
      const part = byMesh.get(hit.object)
      if (!part || !hit.face) continue
      const { a, b, c } = hit.face
      const [cornerA, cornerB, cornerC] = [a, b, c].map((index) => this.corner(part.mesh, index))
      const weights = THREE.Triangle.getBarycoord(hit.point, cornerA!, cornerB!, cornerC!, new THREE.Vector3())
      if (!weights) continue
      return { part, corners: [a, b, c], weights: vectorOf(weights) }
    }
    return null
  }

  private corner(mesh: THREE.Mesh, index: number): THREE.Vector3 {
    return mesh.localToWorld(mesh.getVertexPosition(index, new THREE.Vector3()))
  }

  /** Where a surface point is now, in the model's current pose. */
  worldPosition(point: SurfacePoint): Vector {
    const { mesh } = point.part
    mesh.updateWorldMatrix(true, false)
    const place = new THREE.Vector3()
    point.corners.forEach((index, i) => place.addScaledVector(this.corner(mesh, index), point.weights[i]!))
    return vectorOf(place)
  }

  /** A place in the world as a point of a pane, in the same units as `surfaceAt`. */
  project(place: Vector, rig: Rig, aspect: number, lens: Lens): { x: number; y: number } {
    const point = new THREE.Vector3(...place).project(this.camera(rig, aspect, lens))
    return { x: point.x, y: point.y }
  }

  disposeModel(model: LoadedModel) {
    for (const part of model.parts) {
      part.mesh.geometry.dispose()
      for (const material of Array.isArray(part.painted) ? part.painted : [part.painted]) {
        for (const value of Object.values(material)) if (value instanceof THREE.Texture) value.dispose()
        material.dispose()
      }
    }
  }

  dispose(models: Iterable<LoadedModel>) {
    for (const model of models) this.disposeModel(model)
    for (const material of this.looks.values()) material.dispose()
    this.lines.dispose()
    this.tint.dispose()
    this.checker.dispose()
    this.studio.dispose()
    this.renderer.dispose()
    this.renderer.forceContextLoss()
  }
}
