import { createContext, memo, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ComponentProps, type CSSProperties, type ReactNode } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useChatContext, type ApiClient, type SessionFile, type ToolResultImage, readErrorBody } from '@kayushkin/chat-core'
import { formatBytes } from '../../toolPayloadPreview'
import { mayDrawAsImage, mayPlayAsVideo, textPreviewKind, type TextPreviewKind } from '../../sessionFileAttachments'
import { toolImageGalleryKey, useOpenImage, type GalleryImage } from './ImageGallery'
import {
  FoldToggle,
  SessionFileChip,
  galleryImageOfSharedFile,
  useFoldedSessionFile,
  useSessionFileShown,
  type SessionFileShown,
} from './SessionFileChip'
import { useBeforePaintEffect } from '../../useBeforePaintEffect'
import type { RenderItem, SpanSegment } from '../../transcriptRows'
import { imageGroupFoldKey, sessionFileFoldKey } from '../../foldedSessionFiles'
import { SessionFileLink } from './SessionFileLink'
import { imageGroupLabel, sessionFileViewKind } from '../../sessionFileReferences'
import { SHARED_IMAGE_LIMITS, SHARED_VIDEO_LIMITS, statedMediaSize, type MediaSize } from '../../sharedMediaSizes'
import { useDrawnMediaSize } from './useDrawnMediaSize'

export { galleryImageOfSharedFile }

/** Track only mentions the reader can see. Markdown can turn a path, a link or
 * an id into the same file, and a streaming edit can remove the mention. */
export function useReplyFileMentions(segments: readonly SpanSegment[]) {
  const uploads = useMemo(() => {
    const files = new Map<string, Extract<RenderItem, { kind: 'file' }>>()
    for (const segment of segments) {
      for (const item of segment.items) {
        if (item.kind === 'file' && !files.has(item.file.file_id)) files.set(item.file.file_id, item)
      }
    }
    return files
  }, [segments])
  const [first, setFirst] = useState<ReadonlyMap<string, string>>(() => new Map())
  const register = useCallback((fileId: string, mention: string) => {
    setFirst(current => current.has(fileId) ? current : new Map(current).set(fileId, mention))
    return () => setFirst(current => {
      if (current.get(fileId) !== mention) return current
      const next = new Map(current)
      next.delete(fileId)
      return next
    })
  }, [])
  return useMemo(() => ({ uploads, first, register }), [uploads, first, register])
}

export const ReplyFileMentions = createContext<ReturnType<typeof useReplyFileMentions> | null>(null)

/** Only the first mention in a reply gets the controls. Later mentions keep
 * their words. A reference to a previous reply stays a compact chip. */
export function SharedFileMention({ shown, label, caption, className }: {
  shown: SessionFileShown
  label?: string
  caption?: string
  className?: string
}) {
  const { file, personName } = shown
  const mentions = useContext(ReplyFileMentions)
  const mention = useId()
  const first = mentions?.first.get(file.file_id)
  const register = mentions?.register
  const canPlace = !first || first === mention
  useBeforePaintEffect(() => {
    if (canPlace) return register?.(file.file_id, mention)
  }, [canPlace, register, file.file_id, mention])

  if (mentions && first !== mention) return <>{caption ?? label ?? file.filename}</>
  const uploadedHere = mentions?.uploads.has(file.file_id)
  if (caption !== undefined || (uploadedHere && (mayDrawAsImage(file.media_type) || mayPlayAsVideo(file.media_type)))) {
    return <SharedFileCard file={file} inProse caption={caption} label={label} />
  }
  const preview = textPreviewKind(file)
  return (
    <SessionFileChip file={file} personName={personName} label={label} className={className}
      panelPreview={preview && <TextFilePreview file={file} kind={preview} />} />
  )
}

/**
 * Images, videos and files in the chat: a card for a file shared into the session, a
 * compact grid for several images shared together, and the strip of images a tool
 * result carried. Each image opens the viewer in `ImageGallery.tsx`.
 *
 * Every shared file carries its reference chip (`SessionFileChip.tsx`): the chip's
 * panel holds the file's id, who shared it and where it came from. A picture, a video
 * or a whole group folds away behind its chip, and stays folded in this browser.
 *
 * Every byte comes from the bridge through the host's proxy — a shared file from
 * file-store (`ApiClient.sessionFileContentUrl`), a settled tool image from log-store
 * (`ApiClient.toolResultImageUrl`) — or, for a tool image folded live, from the event
 * itself. Both servers send `nosniff` and a sandbox CSP; this layer adds nothing and
 * decides nothing about which types are safe, it only tries to draw what claims to be
 * an image, or play what claims to be a video, and falls back to a link when the
 * browser cannot.
 */

/** A thumbnail that opens the viewer at its image, inside the session's gallery when
 *  the image is in it. `onUndrawable` fires when the browser cannot draw the bytes, so
 *  the caller can show a link instead of a broken image. */
function ImageThumbnail({
  image,
  className = 'bc-image-thumb',
  imageStyle,
  onLoad,
  onUndrawable,
  children,
}: {
  image: GalleryImage
  className?: string
  imageStyle?: CSSProperties
  onLoad?: (image: HTMLImageElement) => void
  onUndrawable?: () => void
  children?: ReactNode
}) {
  const { open, viewer } = useOpenImage(image)
  return (
    <>
      <button type="button" className={className} onClick={open} title={`View ${image.name}`}>
        <img
          src={image.src}
          alt={image.name}
          loading="lazy"
          decoding="async"
          style={imageStyle}
          onLoad={onLoad && ((event) => onLoad(event.currentTarget))}
          onError={onUndrawable}
        />
        {children}
      </button>
      {viewer}
    </>
  )
}

/** A shared picture on its own in a message, its place kept while it loads. */
function SharedImage({ image, onUndrawable }: { image: GalleryImage; onUndrawable: () => void }) {
  const { style, learn } = useDrawnMediaSize(image.key, SHARED_IMAGE_LIMITS, image.sharedFile && statedMediaSize(image.sharedFile))
  return (
    <ImageThumbnail
      image={image}
      imageStyle={style}
      onLoad={({ naturalWidth, naturalHeight }) => learn({ width: naturalWidth, height: naturalHeight })}
      onUndrawable={onUndrawable}
    />
  )
}

/** An image a tool result carried, as the viewer shows it; null when its bytes are
 *  neither in the event nor addressable yet. */
export function galleryImageOfToolResult(
  api: { toolResultImageUrl: ApiClient['toolResultImageUrl'] },
  sessionId: string | null,
  entryId: string,
  image: ToolResultImage,
  name: string,
): GalleryImage | null {
  const key = toolImageGalleryKey(entryId, image.index)
  if (image.base64Data !== undefined) return { key, src: `data:${image.mediaType};base64,${image.base64Data}`, name }
  if (image.eventId !== undefined && sessionId) {
    const src = api.toolResultImageUrl(sessionId, image.eventId, image.index)
    return { key, src, name, downloadHref: src }
  }
  return null
}

/** Links in a previewed file leave the app in a new tab, so following one does not
 *  lose the chat. */
const PREVIEW_MARKDOWN_COMPONENTS: ComponentProps<typeof ReactMarkdown>['components'] = {
  a: ({ node: _node, ...props }) => <a {...props} target="_blank" rel="noopener noreferrer" />,
}

type PreviewState =
  | { status: 'closed' }
  | { status: 'loading' }
  | { status: 'loaded'; text: string }
  | { status: 'failed'; message: string }

/** A text file's contents, folded under the card until opened. The bytes are fetched
 *  the first time it opens — a transcript with many files should not download them all
 *  — through the host's credentialed fetch, and kept for the life of the card. A
 *  failed fetch says what the server answered; closing and opening again retries it. */
function TextFilePreview({ file, kind }: { file: SessionFile; kind: TextPreviewKind }) {
  const { api } = useChatContext()
  const [state, setState] = useState<PreviewState>({ status: 'closed' })

  const load = async () => {
    setState({ status: 'loading' })
    try {
      const response = await api.fetchFor()(api.sessionFileContentUrl(file.session_id, file.file_id))
      if (!response.ok) {
        const detail = await readErrorBody(response)
        setState({ status: 'failed', message: `${response.status} ${response.statusText} ${detail}`.trim() })
        return
      }
      setState({ status: 'loaded', text: await response.text() })
    } catch (error) {
      setState({ status: 'failed', message: error instanceof Error ? error.message : String(error) })
    }
  }

  return (
    <details
      className="bc-shared-file-preview"
      onToggle={(event) => {
        if (!event.currentTarget.open) return
        if (state.status === 'closed' || state.status === 'failed') void load()
      }}
    >
      <summary>Preview</summary>
      {state.status === 'loading' && <div className="bc-shared-file-preview-note bc-delayed-loading-message">Loading…</div>}
      {state.status === 'failed' && (
        <div className="bc-shared-file-preview-note bc-shared-file-preview-error">Could not load: {state.message}</div>
      )}
      {state.status === 'loaded' && <TextFileBody kind={kind} text={state.text} />}
    </details>
  )
}

export function TextFileBody({ kind, text }: { kind: TextPreviewKind; text: string }) {
  if (kind === 'plain') return <pre className="bc-shared-file-preview-body">{text}</pre>
  return (
    <div className="bc-shared-file-preview-body bc-turns-md">
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={PREVIEW_MARKDOWN_COMPONENTS}>
        {text}
      </ReactMarkdown>
    </div>
  )
}

/** How long a player near the view waits for its first picture, and how long once it knows
 *  the video's length. Past either the buttons show all the same: some phones fetch that
 *  much and no picture until play is pressed, or nothing at all. */
const FIRST_PICTURE_LIMIT_MS = 4000
const FIRST_PICTURE_AFTER_METADATA_LIMIT_MS = 1000

// A single reply can hold many players.
// Fetch metadata once the player approaches the viewport. Leave the source
// attached so native playback, seeking and picture-in-picture keep working.
//
// Until its first picture is drawn the player is an empty frame of the video's size, as a
// picture is while it loads. A browser that has the buttons from the start draws a gray
// box, then a black one, then the picture with a spinner over it.
function SharedVideo({ sizeKey, stated, src, name, onError }: { sizeKey: string; stated?: MediaSize; src: string; name: string; onError: () => void }) {
  const player = useRef<HTMLVideoElement>(null)
  const { style, learn } = useDrawnMediaSize(sizeKey, SHARED_VIDEO_LIMITS, stated)
  const [nearView, setNearView] = useState(false)
  const [playable, setPlayable] = useState(false)
  useEffect(() => {
    const video = player.current
    if (!video || typeof IntersectionObserver === 'undefined') {
      setPlayable(true)
      return
    }
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry?.isIntersecting) return
      observer.disconnect()
      setNearView(true)
    }, { rootMargin: '300px 0px' })
    observer.observe(video)
    return () => observer.disconnect()
  }, [])
  useEffect(() => {
    const video = player.current
    if (!video || !nearView) return
    const showButtons = () => setPlayable(true)
    // `loadeddata` comes before the picture is on the screen, by a black frame or two.
    const saysWhenDrawn: boolean = 'requestVideoFrameCallback' in video
    const drawn = saysWhenDrawn ? video.requestVideoFrameCallback(showButtons) : 0
    if (!saysWhenDrawn) video.addEventListener('loadeddata', showButtons)
    const timers = [setTimeout(showButtons, FIRST_PICTURE_LIMIT_MS)]
    const waitLess = () => timers.push(setTimeout(showButtons, FIRST_PICTURE_AFTER_METADATA_LIMIT_MS))
    video.addEventListener('loadedmetadata', waitLess, { once: true })
    return () => {
      timers.forEach(clearTimeout)
      video.removeEventListener('loadedmetadata', waitLess)
      if (saysWhenDrawn) video.cancelVideoFrameCallback(drawn)
      else video.removeEventListener('loadeddata', showButtons)
    }
  }, [nearView])
  return (
    <video
      ref={player}
      className="bc-shared-file-video"
      src={src}
      controls={playable}
      preload={nearView ? 'metadata' : 'none'}
      aria-label={name}
      style={style}
      onLoadedMetadata={({ currentTarget }) => learn({ width: currentTarget.videoWidth, height: currentTarget.videoHeight })}
      onError={onError}
    />
  )
}

/**
 * One file shared into the session: its reference chip, then the picture when it is an
 * image the server serves inline, the player when it is such a video, and a preview to
 * unfold when it is text. Any file that is not drawn or played carries a Download
 * button, and a View button when it is a web page or a PDF (`SessionFileViewer.tsx`). The fold button puts the picture or video away and leaves
 * the chip, whose panel still shows it.
 *
 * A card in prose uses inline elements so it can sit inside a paragraph.
 * It keeps the link label or the caption from a Markdown image.
 */
export const SharedFileCard = memo(function SharedFileCard({
  file,
  inProse = false,
  caption,
  label,
}: {
  file: SessionFile
  inProse?: boolean
  label?: string
  /** The agent's description of the picture, from the markdown image's alt text. */
  caption?: string
}) {
  const { api } = useChatContext()
  const [undrawable, setUndrawable] = useState(false)
  const shown = useSessionFileShown(file.file_id)
  const { folded, setFolded } = useFoldedSessionFile(sessionFileFoldKey(file.file_id))
  const image = galleryImageOfSharedFile(api, file)
  const drawn = mayDrawAsImage(file.media_type) && !undrawable
  const played = mayPlayAsVideo(file.media_type) && !undrawable
  const previewKind = inProse ? null : textPreviewKind(file)
  const foldable = drawn || played
  // A file the card neither draws nor plays has nothing to click but its chip, so the
  // card carries the two things a reader wants of it: the viewer when it is a web page
  // or a PDF, and the download.
  const viewKind = sessionFileViewKind(file.media_type, file.filename)
  const Block = inProse ? 'span' : 'div'
  return (
    <Block className={`bc-shared-file${inProse ? ' bc-shared-file-in-prose' : ''}`} data-file-id={file.file_id}>
      <span className="bc-shared-file-head">
        {foldable && <FoldToggle folded={folded} onToggle={() => setFolded(!folded)} what={file.filename} />}
        <SessionFileChip file={file} personName={shown?.personName ?? null} label={label} showThumbnail={folded} />
        <span className="bc-shared-file-size">{formatBytes(file.size_bytes)}</span>
        {!foldable && viewKind && (
          <SessionFileLink file={file} className="bc-shared-file-action">View</SessionFileLink>
        )}
        {!foldable && (
          <a className="bc-shared-file-action" href={image.downloadHref} download={file.filename}>Download</a>
        )}
      </span>
      {drawn && !folded ? (
        <SharedImage key={image.key} image={image} onUndrawable={() => setUndrawable(true)} />
      ) : null}
      {played && !folded ? (
        <SharedVideo key={image.src} sizeKey={image.key} stated={statedMediaSize(file)} src={image.src} name={file.filename} onError={() => setUndrawable(true)} />
      ) : null}
      {caption && !folded ? <span className="bc-shared-file-caption">{caption}</span> : null}
      {previewKind && <TextFilePreview file={file} kind={previewKind} />}
    </Block>
  )
})

/**
 * Several images shared one after another, as one grid of tiles with each image's
 * chip under its tile, rather than a full-size card each down the page. A tile opens
 * the viewer; the chip says where the image came from. Folded, the group is its
 * heading and the row of chips.
 */
export const SharedImageGrid = memo(function SharedImageGrid({ files }: { files: readonly SessionFile[] }) {
  const { api } = useChatContext()
  const { folded, setFolded } = useFoldedSessionFile(imageGroupFoldKey(files[0]!.file_id))
  const label = imageGroupLabel(files.length)
  return (
    <div className="bc-image-group" data-folded={folded ? 'true' : 'false'}>
      <div className="bc-image-group-head">
        <FoldToggle folded={folded} onToggle={() => setFolded(!folded)} what={label} />
        <span className="bc-image-group-label">{label}</span>
      </div>
      {folded ? (
        <div className="bc-image-group-chips" role="group" aria-label={label}>
          {files.map((file) => (
            <GridFileChip key={file.file_id} file={file} showThumbnail />
          ))}
        </div>
      ) : (
        <div className="bc-image-grid" role="group" aria-label={label}>
          {files.map((file) => (
            <figure key={file.file_id} className="bc-image-grid-item" data-file-id={file.file_id}>
              <ImageThumbnail image={galleryImageOfSharedFile(api, file)} className="bc-image-grid-tile" />
              <figcaption className="bc-image-grid-caption">
                <GridFileChip file={file} showThumbnail={false} />
              </figcaption>
            </figure>
          ))}
        </div>
      )}
    </div>
  )
}, (previous, next) => previous.files.length === next.files.length && previous.files.every((file, i) => file === next.files[i]))

/** One image's chip in a group: its name alone, since a tile is narrow; the id is on
 *  the chip's title and in its panel. */
function GridFileChip({ file, showThumbnail }: { file: SessionFile; showThumbnail: boolean }) {
  const shown = useSessionFileShown(file.file_id)
  return <SessionFileChip file={file} personName={shown?.personName ?? null} showThumbnail={showThumbnail} showId={false} />
}

/** The images a tool result carried — a screenshot, an image file the agent read. */
export function ToolResultImageStrip({
  sessionId,
  entryId,
  images,
  toolName,
}: {
  sessionId: string | null
  entryId: string
  images: readonly ToolResultImage[]
  toolName: string
}) {
  const { api } = useChatContext()
  const shown = images.flatMap((image, position) => {
    const galleryImage = galleryImageOfToolResult(api, sessionId, entryId, image, `${toolName} image ${position + 1}`)
    return galleryImage ? [galleryImage] : []
  })
  if (shown.length === 0) return null
  return (
    <div className="bc-tool-images">
      {shown.map((image) => (
        <ImageThumbnail key={image.key} image={image} />
      ))}
    </div>
  )
}
