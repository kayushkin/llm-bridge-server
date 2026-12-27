import { useEffect, useRef, useState } from 'react'
import type { MountedViewer, ViewerHost } from '../viewerKit'

/**
 * One .glb in the viewer every interactive page uses (`src/viewerKit`), drawn in this
 * page rather than in a frame: a model is data, and runs no script.
 *
 * New `bytes` for the same name replace the model and leave the camera where it was, so a
 * model an agent is still working on can be watched. three.js loads with the first viewer
 * opened, so no other page carries it.
 */
export function ModelViewer({ filename, bytes, host }: { filename: string; bytes: Uint8Array; host: ViewerHost }) {
  const container = useRef<HTMLDivElement>(null)
  const viewer = useRef<MountedViewer | null>(null)
  const latestBytes = useRef(bytes)
  const latestHost = useRef(host)
  latestHost.current = host
  const [problem, setProblem] = useState<string | null>(null)

  useEffect(() => {
    let gone = false
    let mounted: MountedViewer | null = null
    import('../viewerKit').then(({ mountViewer, describeSingleModel }) => {
      if (gone) return
      mounted = viewer.current = mountViewer(container.current!, describeSingleModel(filename), async () => latestBytes.current)
      mounted.setHost({
        markUp: (...snapshot) => latestHost.current.markUp(...snapshot),
        close: () => latestHost.current.close?.(),
      })
    }).catch((error: unknown) => {
      if (!gone) setProblem(error instanceof Error ? error.message : String(error))
    })
    return () => {
      gone = true
      mounted?.dispose()
      viewer.current = null
    }
  }, [filename])

  useEffect(() => {
    if (latestBytes.current === bytes) return
    latestBytes.current = bytes
    // A model that cannot be read says so in its own pane.
    void viewer.current?.refresh()
  }, [bytes])

  return (
    <div className="bc-model-viewer">
      {problem && <p role="alert">Could not start the 3D view: {problem}</p>}
      <div ref={container} className="bc-model-viewer-body" />
    </div>
  )
}
