import { useCallback, useEffect, useState } from 'react'

/** A picture a 3D viewer took of itself, on its way to the picture editor. */
export interface ViewerSnapshot {
  src: string
  name: string
  /** What the viewer was showing, in words an agent can draw the same view from. */
  showing: string
}

/** Holds one snapshot while it is marked up, and lets go of its bytes after. */
export function useSnapshotToMarkUp() {
  const [snapshot, setSnapshot] = useState<ViewerSnapshot | null>(null)
  useEffect(() => () => { if (snapshot) URL.revokeObjectURL(snapshot.src) }, [snapshot])
  const markUp = useCallback((picture: Blob, name: string, showing: string) => {
    setSnapshot({ src: URL.createObjectURL(picture), name, showing })
  }, [])
  const closeSnapshot = useCallback(() => setSnapshot(null), [])
  return { snapshot, markUp, closeSnapshot }
}
