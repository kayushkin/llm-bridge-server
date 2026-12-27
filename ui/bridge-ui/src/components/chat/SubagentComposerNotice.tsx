import { useSessionNames } from '@kayushkin/chat-core'
import styles from './Chat.module.css'

/** What stands where the composer would be on a subagent that runs inside its parent's
 *  process. The server takes no message for one (409 `not_bridge_controlled`), so a text
 *  box there would lose whatever was typed into it. */
export default function SubagentComposerNotice({
  parentSessionId,
  onOpenSession,
}: {
  parentSessionId: string
  onOpenSession: (sessionId: string) => void
}) {
  const sessionName = useSessionNames(parentSessionId ? [parentSessionId] : [])
  return (
    <SubagentNotice
      parentName={sessionName(parentSessionId)}
      onOpenParent={parentSessionId ? () => onOpenSession(parentSessionId) : undefined}
    />
  )
}

export function SubagentNotice({ parentName, onOpenParent }: { parentName: string; onOpenParent?: () => void }) {
  return (
    <div className={`bc-subagent-notice ${styles.subagentNotice}`}>
      <span>This sub-agent takes messages only from the session that started it.</span>
      {onOpenParent && (
        <button type="button" className="bc-ctrl-btn" onClick={onOpenParent}>
          ↖ Open {parentName || 'that session'}
        </button>
      )}
    </div>
  )
}
