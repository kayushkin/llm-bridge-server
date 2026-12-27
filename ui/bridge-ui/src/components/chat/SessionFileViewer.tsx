import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { useChatContext, type SessionFile, readErrorBody } from '@kayushkin/chat-core'
import { formatBytes } from '../../toolPayloadPreview'
import { linkedFileId, sessionFileViewKind, sessionFileKind, type SessionFileViewKind } from '../../sessionFileReferences'
import { textPreviewKind } from '../../sessionFileAttachments'
import { ImageGalleryViewer } from './ImageGallery'
import { CopySessionFileLink } from './SessionFileLink'
import { galleryImageOfSharedFile, TextFileBody } from './SharedFiles'
import { useRefChipServer } from './refChipServer'
import { EMPTY_MARKUP } from '../../imageMarkup'
import { hostMessage, readPageMessage } from '../../viewerKit/hostMessages'
import type { ViewerHost } from '../../viewerKit'
import { ModelViewer } from '../ModelViewer'
import { ImageMarkupEditor } from './ImageMarkupEditor'
import { useSnapshotToMarkUp } from './useSnapshotToMarkUp'

/** A bookmark must work before the message that shared the file has loaded. */
export function LinkedSessionFile({ sessionId }: { sessionId: string }) {
  const [params, setParams] = useSearchParams()
  const { state } = useLocation()
  const navigate = useNavigate()
  const server = useRefChipServer()
  const fileId = linkedFileId(params, sessionId, server?.connectionId ?? null)
  if (!fileId) return null
  function close() {
    if (state?.openedFromChat) {
      navigate(-1)
      return
    }
    const next = new URLSearchParams(params)
    next.delete('file')
    setParams(next, { replace: true })
  }
  return <SessionFileViewer key={JSON.stringify([server?.connectionId, sessionId, fileId])}
    sessionId={sessionId} fileId={fileId} onClose={close} />
}

/**
 * The file viewer uses the same authenticated file list and downloads as the chat.
 *
 * **A web page never runs as this site.** The server serves a shared page only as a
 * download, because a page shown from the site's own address would act with the
 * reader's sign-in. So the viewer fetches the bytes itself and hands them to a frame
 * as `srcdoc` with `sandbox="allow-scripts allow-downloads"`: the page's scripts run,
 * which is what makes an agent's interactive comparison work, but in an origin of
 * their own. They cannot read this site’s cookies or storage, open a window, submit a form
 * or move the tab. They can offer a download, for a viewer's Save buttons. The sandbox
 * does not block all network requests.
 * `srcdoc` rather than an address, so the page has no address to open outside the
 * frame. A page built from several files shows without the ones beside it; the
 * download has them all only when the agent shared an archive.
 *
 * **A page can ask for two things**, by posting a message (`viewerKit/hostMessages.ts`):
 * to close, and to open the picture editor on a picture of itself. Only the frame's own
 * messages are read, anything else in them is dropped, and nothing reaches the chat
 * before the person presses Attach and then Send. Pages made with `bridge-viewer` use this.
 *
 * A .glb is data, so it opens in the same 3D viewer right here, with no frame.
 *
 * A PDF holds nothing a browser runs as the site, so it opens in the browser's own
 * reader from the bytes fetched here. A browser with no reader in a frame — most
 * phones — shows the frame empty, and the download in the bar is the way through.
 */

type FileLookup =
  | { status: 'loading' }
  | { status: 'found'; file: SessionFile }
  | { status: 'failed'; message: string }

function SessionFileViewer({ sessionId, fileId, onClose }: { sessionId: string; fileId: string; onClose: () => void }) {
  const { api } = useChatContext()
  const [lookup, setLookup] = useState<FileLookup>({ status: 'loading' })
  useEffect(() => {
    let current = true
    api.sessionFiles(sessionId).then(files => {
      if (!current) return
      const file = files.find(item => item.session_id === sessionId && item.file_id === fileId)
      setLookup(file ? { status: 'found', file } : { status: 'failed', message: 'This file is not in this session.' })
    }).catch(error => {
      if (current) setLookup({ status: 'failed', message: error instanceof Error ? error.message : String(error) })
    })
    return () => { current = false }
  }, [api, sessionId, fileId])

  const file = lookup.status === 'found' ? lookup.file : null
  if (file && sessionFileKind(file.media_type) === 'image') {
    return <ImageGalleryViewer images={[galleryImageOfSharedFile(api, file)]} startIndex={0} onClose={onClose} />
  }
  return <FileDialog lookup={lookup} fileId={fileId} downloadHref={api.sessionFileContentUrl(sessionId, fileId)} onClose={onClose} />
}

type Loaded =
  | { status: 'loading' }
  | { status: 'page'; markup: string }
  | { status: 'text'; text: string }
  | { status: 'pdf'; address: string }
  | { status: 'model'; bytes: Uint8Array }
  | { status: 'failed'; message: string }

function InteractivePage({ name, markup, host }: { name: string; markup: string; host: ViewerHost }) {
  const frame = useRef<HTMLIFrameElement>(null)
  const latestHost = useRef(host)
  latestHost.current = host
  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      const page = frame.current?.contentWindow
      if (!page || event.source !== page) return
      const message = readPageMessage(event.data)
      if (!message) return
      if (message.type === 'close') latestHost.current.close?.()
      else if (message.type === 'mark-up') latestHost.current.markUp(message.picture, message.name, message.showing)
      // The frame's origin is opaque, so there is no origin to name.
      else page.postMessage(hostMessage(), '*')
    }
    window.addEventListener('message', onMessage)
    return () => window.removeEventListener('message', onMessage)
  }, [])
  return <iframe ref={frame} className="bc-file-viewer-frame" title={name} sandbox="allow-scripts allow-downloads"
    referrerPolicy="no-referrer" srcDoc={markup} onLoad={() => frame.current?.focus()} />
}

function FileContent({ file, viewKind, downloadHref, host }: {
  file: SessionFile
  viewKind: SessionFileViewKind | null
  downloadHref: string
  host: ViewerHost
}) {
  const { api } = useChatContext()
  const [loaded, setLoaded] = useState<Loaded>({ status: 'loading' })
  const preview = textPreviewKind(file)
  const video = sessionFileKind(file.media_type) === 'video'

  useEffect(() => {
    if (video || (!viewKind && !preview)) return
    const controller = new AbortController()
    let current = true
    let address: string | null = null
    const load = async (): Promise<void> => {
      try {
        const response = await api.fetchFor()(downloadHref, { signal: controller.signal })
        if (!response.ok) {
          const detail = await readErrorBody(response)
          if (current) setLoaded({ status: 'failed', message: `${response.status} ${response.statusText} ${detail}`.trim() })
          return
        }
        if (!viewKind) {
          const text = await response.text()
          if (current) setLoaded({ status: 'text', text })
          return
        }
        if (viewKind === 'model') {
          const bytes = new Uint8Array(await response.arrayBuffer())
          if (current) setLoaded({ status: 'model', bytes })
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
  }, [api, downloadHref, viewKind, video, preview])

  if (video) {
    return <video className="bc-file-viewer-video" controls aria-label={file.filename}
      src={api.sessionFileContentUrl(file.session_id, file.file_id, { inline: true })} />
  }
  if (!viewKind && !preview) {
    return <p className="bc-file-viewer-message">Download this file to open it on your device.</p>
  }
  switch (loaded.status) {
    case 'loading': return <div className="bc-file-viewer-message bc-delayed-loading-message">Loading {file.filename}…</div>
    case 'failed': return <div className="bc-file-viewer-message bc-file-viewer-error" role="alert">Could not load {file.filename}: {loaded.message}</div>
    case 'text': return <TextFileBody kind={preview!} text={loaded.text} />
    case 'page': return <InteractivePage name={file.filename} markup={loaded.markup} host={host} />
    case 'model': return <ModelViewer filename={file.filename} bytes={loaded.bytes} host={host} />
    case 'pdf': return <iframe className="bc-file-viewer-frame" title={file.filename} src={loaded.address} />
  }
}

function FileDialog({ lookup, fileId, downloadHref, onClose }: {
  lookup: FileLookup
  fileId: string
  downloadHref: string
  onClose: () => void
}) {
  const file = lookup.status === 'found' ? lookup.file : null
  const name = file ? file.filename : fileId
  const viewKind = file && sessionFileViewKind(file.media_type, file.filename)
  const { snapshot, markUp, closeSnapshot } = useSnapshotToMarkUp()

  // Escape closes while the keys reach this window. Once the reader clicks into the
  // frame its keys are the frame's own: a bridge-viewer page passes Escape on, and for any
  // other the Close button is the way out. The 3D viewer uses Escape first to put down a
  // tool, and the picture editor to go back.
  useEffect(() => {
    if (snapshot || viewKind === 'model') return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      onClose()
    }
    // Capture, so the chat's own shortcuts underneath never see a key meant here.
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [onClose, snapshot, viewKind])

  // The page under the viewer must not scroll while it is open.
  useEffect(() => {
    const previous = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = previous
    }
  }, [])

  return createPortal(
    <div className="bc-gallery bc-file-viewer" role="dialog" aria-modal="true" aria-label={`File viewer: ${name}`}>
      <div className="bc-gallery-bar">
        <span className="bc-gallery-name" title={name}>{name}</span>
        {file && <span className="bc-gallery-size">{formatBytes(file.size_bytes)}</span>}
        {(viewKind === 'page' || viewKind === 'archive') && (
          <span className="bc-file-viewer-note" title="The page runs in an isolated frame.">
            sandboxed
          </span>
        )}
        <span className="bc-gallery-spacer" />
        {file && <>
          <CopySessionFileLink file={file} className="bc-gallery-btn" />
          <a className="bc-gallery-btn" href={downloadHref} download={file.filename}>Download</a>
        </>}
        <button type="button" className="bc-gallery-btn" onClick={onClose} aria-label="Close" title="Close (Esc)">
          ✕
        </button>
      </div>
      <div className="bc-file-viewer-stage">
        {lookup.status === 'failed' && <div className="bc-file-viewer-message bc-file-viewer-error" role="alert">
          Could not open {fileId}: {lookup.message}
        </div>}
        {lookup.status === 'loading' && <div className="bc-file-viewer-message bc-delayed-loading-message">Opening {fileId}…</div>}
        {file && <FileContent file={file} viewKind={viewKind} downloadHref={downloadHref} host={{ markUp, close: onClose }} />}
      </div>
      {file && snapshot && (
        <div className="bc-markup-overlay">
          <ImageMarkupEditor src={snapshot.src} name={snapshot.name} mediaType="image/png" source={file.file_id} showing={snapshot.showing}
            initialMarkup={EMPTY_MARKUP} onClose={closeSnapshot} onAttached={onClose} />
        </div>
      )}
    </div>,
    document.body,
  )
}
