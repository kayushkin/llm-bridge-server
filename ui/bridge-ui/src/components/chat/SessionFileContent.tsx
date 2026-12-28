import { useEffect, useRef, useState } from 'react'
import { useChatContext, type SessionFile, readErrorBody } from '@kayushkin/chat-core'
import { sessionFileKind, sessionFileViewKind } from '../../sessionFileReferences'
import { textPreviewKind } from '../../sessionFileAttachments'
import { TextFileBody } from './SharedFiles'
import { hostMessage, readPageMessage } from '../../viewerKit/hostMessages'
import type { ViewerHost } from '../../viewerKit'
import { ModelViewer } from '../ModelViewer'

type Loaded =
  | { status: 'loading' }
  | { status: 'page'; markup: string }
  | { status: 'text'; text: string }
  | { status: 'pdf'; address: string }
  | { status: 'model'; bytes: Uint8Array }
  | { status: 'failed'; message: string }

function InteractivePage({ name, markup, host, takesFocus }: { name: string; markup: string; host: ViewerHost; takesFocus: boolean }) {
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
    referrerPolicy="no-referrer" srcDoc={markup}
    onLoad={() => { if (takesFocus) frame.current?.focus() }} />
}

/** A shared file that is not a picture, open in whatever box it is put in: a page in its
 *  sandboxed frame, a model in the 3D viewer, a video, a PDF or text. The file viewer and
 *  each side of the side-by-side view draw it. */
export function SessionFileContent({ file, host, takesFocus }: {
  file: SessionFile
  host: ViewerHost
  /** Whether a page takes the keys as soon as it has loaded. */
  takesFocus: boolean
}) {
  const { api } = useChatContext()
  const viewKind = sessionFileViewKind(file.media_type, file.filename)
  const downloadHref = api.sessionFileContentUrl(file.session_id, file.file_id)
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
    case 'page': return <InteractivePage name={file.filename} markup={loaded.markup} host={host} takesFocus={takesFocus} />
    case 'model': return <ModelViewer filename={file.filename} bytes={loaded.bytes} host={host} />
    case 'pdf': return <iframe className="bc-file-viewer-frame" title={file.filename} src={loaded.address} />
  }
}
