import { Link } from 'react-router-dom'
import { useBridgeConfig } from '../../context'
import { previewsOfSession, sessionHeaderPreviewLinks } from '../../devServerPreviews'
import { useDevServerPreviews } from '../../useDevServerPreviews'

/** A "View :port" link in the session header for each server this session's
 *  agent is running. The chat's default view draws no tool calls, so a link
 *  on the Bash call alone would be seen only in Raw; this one is always
 *  there while the server listens. When the session runs more servers than
 *  the header has room to name (a test suite opens many at once), one link
 *  gives their number and opens the Previews page, which lists them. Draws
 *  nothing on a host with no preview list. */
export function SessionPreviewLinks({ sessionId }: { sessionId: string }) {
  const { routes } = useBridgeConfig()
  const { previews } = useDevServerPreviews()
  const links = sessionHeaderPreviewLinks(previewsOfSession(previews, sessionId))
  if (links.kind === 'count') {
    return (
      <Link
        className="bc-tool-preview-link"
        to={routes.previews}
        title={`This session runs ${links.count} servers; list them on the Previews page`}
      >
        View {links.count} servers
      </Link>
    )
  }
  return (
    <>
      {links.previews.map(preview => (
        <Link
          key={preview.port}
          className="bc-tool-preview-link"
          to={`${routes.previews}?port=${preview.port}`}
          title={`Show the server this session runs on port ${preview.port} (${preview.working_directory})`}
        >
          View :{preview.port}
        </Link>
      ))}
    </>
  )
}
