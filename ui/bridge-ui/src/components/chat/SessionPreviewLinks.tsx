import { Link } from 'react-router-dom'
import { useBridgeConfig } from '../../context'
import { previewsOfSession, sessionHeaderPreviewLinks } from '../../devServerPreviews'
import { useDevServerPreviews } from '../../useDevServerPreviews'
import { HeaderIcon } from './HeaderIcon'
import styles from './Chat.module.css'

/** A link in the session header for each server this session's agent is
 *  running: an eye and the port. The chat's default view draws no tool calls,
 *  so a link on the Bash call alone would be seen only in Raw; this one is
 *  always there while the server listens. When the session runs more servers
 *  than the header has room to name (a test suite opens many at once), one
 *  link gives their number and opens the Previews page, which lists them.
 *  A narrow header keeps the eye and drops the port, and shows the number of
 *  servers as a badge on the eye; the words stay in the link's title and its
 *  accessible name. Draws nothing on a host with no preview list. */
export function SessionPreviewLinks({ sessionId }: { sessionId: string }) {
  const { routes } = useBridgeConfig()
  const { previews } = useDevServerPreviews()
  const links = sessionHeaderPreviewLinks(previewsOfSession(previews, sessionId))
  if (links.kind === 'count') {
    return <ServerCountLink count={links.count} to={routes.previews} />
  }
  return (
    <>
      {links.previews.map(preview => {
        const title = `Show the server this session runs on port ${preview.port} (${preview.working_directory})`
        return (
          <Link
            key={preview.port}
            className={`bc-header-preview ${styles.previewLink}${links.previews.length > 1 ? ` ${styles.previewLinkWideOnly}` : ''}`}
            to={`${routes.previews}?port=${preview.port}`}
            title={title}
            aria-label={title}
          >
            <HeaderIcon name="eye" small />
            <span className={styles.previewLinkWords}>:{preview.port}</span>
          </Link>
        )
      })}
      {/* Two eyes with no port beside them would not say which is which, so a narrow
          header swaps them for the one link with their number. */}
      {links.previews.length > 1 && (
        <ServerCountLink count={links.previews.length} to={routes.previews} narrowOnly />
      )}
    </>
  )
}

/** One link for several servers: an eye and their number, to the Previews page. */
function ServerCountLink({ count, to, narrowOnly = false }: { count: number; to: string; narrowOnly?: boolean }) {
  const title = `This session runs ${count} servers; list them on the Previews page`
  return (
    <Link
      className={`bc-header-preview ${styles.previewLink}${narrowOnly ? ` ${styles.previewLinkNarrowOnly}` : ''}`}
      to={to}
      title={title}
      aria-label={title}
    >
      <HeaderIcon name="eye" small />
      <span className={styles.previewLinkWords}>{count} servers</span>
      <span className={styles.previewLinkBadge} aria-hidden>{count}</span>
    </Link>
  )
}
