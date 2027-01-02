import type { MouseEvent, ReactNode } from 'react'
import { GroupWaitingFilterToggle } from './QuestionMarkers'
import { clickOpensOrClosesGroup, groupCountText } from '../../sidebarGroupHeaders'
import { tooltip } from '../../tooltip'
import styles from './Chat.module.css'

interface SidebarGroupHeaderProps {
  label: string
  /** Drawn quietly after the label: what a project sits under, or the projects that
   *  share their area's header. */
  besideLabel?: string
  /** The picture before the label. */
  icon: string
  /** The hover label of the name, when the group has more to say than its label. */
  hoverLabel?: string
  /** The project the group is, for a host's styles and its checks. */
  projectId?: string
  collapsed: boolean
  /** Every session the group holds. */
  sessionCount: number
  /** How many of them wait on the operator. */
  waitingCount: number
  /** Whether the group shows only its waiting sessions. */
  onlyWaiting: boolean
  onToggleCollapsed: () => void
  onQuestionMarkerClick: () => void
  onContextMenu?: (event: MouseEvent<HTMLDivElement>) => void
  /** Controls of the header's own, drawn between the name and the `?`. Each
   *  carries `GROUP_HEADER_OWN_CONTROL_ATTRIBUTE`, or its click would also open
   *  or close the group. */
  children?: ReactNode
}

/**
 * The header of one group in the chat sidebar: a folder, or a project when the
 * list is grouped by project. Both draw through this, so they cannot drift.
 *
 * **The whole strip opens and closes the group**, not only the button around the
 * name: the row takes the click, wherever on it the click lands, unless it landed
 * on a control with its own job (`clickOpensOrClosesGroup`). The button is there
 * for the keyboard and for `aria-expanded`, and has no handler of its own: Enter,
 * Space or a click on it reaches the row as a click.
 */
export function SidebarGroupHeader({
  label,
  besideLabel,
  icon,
  hoverLabel,
  projectId,
  collapsed,
  sessionCount,
  waitingCount,
  onlyWaiting,
  onToggleCollapsed,
  onQuestionMarkerClick,
  onContextMenu,
  children,
}: SidebarGroupHeaderProps) {
  return (
    <div
      className="bc-folder-header"
      data-project-id={projectId}
      data-only-waiting={onlyWaiting ? '' : undefined}
      onClick={(event) => {
        if (clickOpensOrClosesGroup(event.target as Element)) onToggleCollapsed()
      }}
      onContextMenu={onContextMenu}
    >
      <button type="button" className={styles.folderHeaderMain} aria-expanded={!collapsed} {...tooltip(hoverLabel)}>
        <span className="bc-folder-chevron">{collapsed ? '▸' : '▾'}</span>
        <span className="bc-folder-icon">{icon}</span>
        <span className={besideLabel ? 'bc-folder-name bc-folder-name-with-parent' : 'bc-folder-name'}>{label}</span>
        {besideLabel && <span className="bc-folder-parent">{besideLabel}</span>}
        <span className="bc-folder-count">{groupCountText(sessionCount, waitingCount, onlyWaiting)}</span>
      </button>
      {children}
      <GroupWaitingFilterToggle
        groupLabel={label}
        sessionCount={sessionCount}
        waitingCount={waitingCount}
        collapsed={collapsed}
        onlyWaiting={onlyWaiting}
        onClick={onQuestionMarkerClick}
      />
    </div>
  )
}
