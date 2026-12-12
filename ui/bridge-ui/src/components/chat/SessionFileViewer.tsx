import { useEffect, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useChatContext, type SessionFile } from '@kayushkin/chat-core'
import { formatBytes } from '../../toolPayloadPreview'
import { sessionFileViewKind, type SessionFileViewKind } from '../../sessionFileReferences'

/**
 * The viewer for a shared file that is a web page or a PDF: the file over the whole
 * window, with its name, a download and a close button above it.
 *
 * **A web page never runs as this site.** The server serves a shared page only as a
 * download, because a page shown from the site's own address would act with the
 * reader's sign-in. So the viewer fetches the bytes itself and hands them to a frame
 * as `srcdoc` with `sandbox="allow-scripts"` and nothing else: the page's scripts run,
 * which is what makes an agent's interactive comparison work, but in an origin of
 * their own. They cannot read this site’s cookies or storage, open a window, submit a form
 * or move the tab. The sandbox does not block all network requests.
 * `srcdoc` rather than an address, so the page has no address to open outside the
 * frame. A page built from several files shows without the ones beside it; the
 * download has them all only when the agent shared an archive.
 *
 * A PDF holds nothing a browser runs as the site, so it opens in the browser's own
 * reader from the bytes fetched here. A browser with no reader in a frame — most
 * phones — shows the frame empty, and the download in the bar is the way through.
 */

type Loaded =
  | { status: 'loading' }
  | { status: 'page'; markup: string }
  | { status: 'pdf'; address: string }
  | { status: 'failed'; message: string }

/** Opens one shared file in the viewer. `viewKind` is null for a file the viewer
 *  cannot show, and `open` then does nothing: the caller offers only the download. */
export function useOpenSessionFile(file: SessionFile): {
  viewKind: SessionFileViewKind | null
  open: () => void
  viewer: ReactNode
} {
  const [shown, setShown] = useState(false)
  const viewKind = sessionFileViewKind(file.media_type, file.filename)
  return {
    viewKind,
    open: () => {
      if (viewKind) setShown(true)
    },
    viewer: shown && viewKind ? <SessionFileViewer file={file} viewKind={viewKind} onClose={() => setShown(false)} /> : null,
  }
}

function SessionFileViewer({
  file,
  viewKind,
  onClose,
}: {
  file: SessionFile
  viewKind: SessionFileViewKind
  onClose: () => void
}) {
  const { api } = useChatContext()
  const [loaded, setLoaded] = useState<Loaded>({ status: 'loading' })
  const downloadHref = api.sessionFileContentUrl(file.session_id, file.file_id)

  useEffect(() => {
    const controller = new AbortController()
    let current = true
    let address: string | null = null
    const load = async (): Promise<void> => {
      try {
        const response = await api.fetchFor()(downloadHref, { signal: controller.signal })
        if (!response.ok) {
          const detail = await response.text()
          if (current) setLoaded({ status: 'failed', message: `${response.status} ${response.statusText} ${detail}`.trim() })
          return
        }
        if (viewKind !== 'pdf') {
          const markup = viewKind === 'page'
            ? await response.text()
            : await (await import('../../viewerArchive')).readViewerArchive(await response.blob(), controller.signal)
          if (current) setLoaded({ status: 'page', markup })
          return
        }
        const bytes = await response.arrayBuffer()
        if (!current) return
        address = URL.createObjectURL(new Blob([bytes], { type: 'application/pdf' }))
        setLoaded({ status: 'pdf', address })
      } catch (error) {
        if (current) setLoaded({ status: 'failed', message: error instanceof Error ? error.message : String(error) })
      }
    }
    void load()
    return () => {
      current = false
      controller.abort()
      if (address) URL.revokeObjectURL(address)
    }
  }, [api, downloadHref, viewKind])

  // Escape closes while the keys reach this window. Once the reader clicks into the
  // frame its keys are the frame's own, and the Close button is the way out.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      onClose()
    }
    // Capture, so the chat's own shortcuts underneath never see a key meant here.
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [onClose])

  // The page under the viewer must not scroll while it is open.
  useEffect(() => {
    const previous = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = previous
    }
  }, [])

  return createPortal(
    <div className="bc-gallery bc-file-viewer" role="dialog" aria-modal="true" aria-label={`File viewer: ${file.filename}`}>
      <div className="bc-gallery-bar">
        <span className="bc-gallery-name" title={file.filename}>{file.filename}</span>
        <span className="bc-gallery-size">{formatBytes(file.size_bytes)}</span>
        {viewKind !== 'pdf' && (
          <span className="bc-file-viewer-note" title="The page runs in an isolated frame.">
            sandboxed
          </span>
        )}
        <span className="bc-gallery-spacer" />
        <a className="bc-gallery-btn" href={downloadHref} download={file.filename} title="Download">
          Download
        </a>
        <button type="button" className="bc-gallery-btn" onClick={onClose} aria-label="Close" title="Close (Esc)">
          ✕
        </button>
      </div>
      <div className="bc-file-viewer-stage">
        {loaded.status === 'loading' && <div className="bc-file-viewer-message bc-delayed-loading-message">Loading {file.filename}…</div>}
        {loaded.status === 'failed' && (
          <div className="bc-file-viewer-message bc-file-viewer-error" role="alert">
            Could not load {file.filename}: {loaded.message}
          </div>
        )}
        {loaded.status === 'page' && (
          <iframe
            className="bc-file-viewer-frame"
            title={file.filename}
            sandbox="allow-scripts"
            referrerPolicy="no-referrer"
            srcDoc={loaded.markup}
          />
        )}
        {loaded.status === 'pdf' && <iframe className="bc-file-viewer-frame" title={file.filename} src={loaded.address} />}
      </div>
    </div>,
    document.body,
  )
}
