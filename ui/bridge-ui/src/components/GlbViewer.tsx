import { readErrorBody } from '@kayushkin/chat-core'
import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { useBridgeConfig } from '../context'
import { EMPTY_MARKUP } from '../imageMarkup'
import { ModelViewer } from './ModelViewer'
import { ImageMarkupEditor } from './chat/ImageMarkupEditor'
import { useSnapshotToMarkUp } from './chat/useSnapshotToMarkUp'
import styles from './BridgeThreeDimensionalModels.module.css'

/**
 * One .glb the host lists, in the shared viewer. A new `url` (the page adds the file's
 * time to it) loads the file again and keeps the camera where the person left it.
 */
export function GlbViewer({ url, label }: { url: string; label: string }) {
  const { fetch: fetchFn } = useBridgeConfig()
  const [bytes, setBytes] = useState<Uint8Array | null>(null)
  const [error, setError] = useState<string | null>(null)
  const { snapshot, markUp, closeSnapshot } = useSnapshotToMarkUp()

  useEffect(() => {
    let cancelled = false
    setError(null)
    void (async () => {
      const response = await fetchFn(url)
      if (!response.ok) throw new Error(`${response.status}: ${await readErrorBody(response)}`)
      return new Uint8Array(await response.arrayBuffer())
    })().then(
      (loaded) => { if (!cancelled) setBytes(loaded) },
      (cause) => { if (!cancelled) setError(String(cause)) },
    )
    return () => { cancelled = true }
  }, [fetchFn, url])

  return (
    <div className={styles.glbViewer}>
      <div className={styles.glbCanvas} aria-label={`3D view of ${label}`}>
        {bytes ? <ModelViewer filename={label} bytes={bytes} host={{ markUp }} />
          : !error && <p className={`${styles.muted} bc-delayed-loading-message`}>Loading…</p>}
      </div>
      <div className={styles.glbBar}><a href={url} download>Download</a></div>
      {error && <pre className={styles.error}>{error}</pre>}
      {snapshot && createPortal(
        <div className="bc-gallery bc-markup-overlay">
          <ImageMarkupEditor src={snapshot.src} name={snapshot.name} mediaType="image/png" source={label} showing={snapshot.showing}
            initialMarkup={EMPTY_MARKUP} onClose={closeSnapshot} onAttached={closeSnapshot} />
        </div>,
        document.body,
      )}
    </div>
  )
}
