import { useSessionNames } from '@kayushkin/chat-core'
import { AddressedButton } from '../AddressedButton'
import styles from './Chat.module.css'
import { useSessionAddress } from './useSessionAddress'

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
  const sessionAddress = useSessionAddress()
  return (
    <SubagentNotice
      parentName={sessionName(parentSessionId)}
      parentAddress={parentSessionId ? sessionAddress(parentSessionId) : null}
      onOpenParent={parentSessionId ? () => onOpenSession(parentSessionId) : undefined}
    />
  )
}

export function SubagentNotice({ parentName, parentAddress, onOpenParent }: {
  parentName: string
  /** The chat's address for the parent, or null when it has none. */
  parentAddress: string | null
  onOpenParent?: () => void
}) {
  return (
    <div className={`bc-subagent-notice ${styles.subagentNotice}`}>
      <span>This sub-agent takes messages only from the session that started it.</span>
      {onOpenParent && (
        <AddressedButton href={parentAddress} className="bc-ctrl-btn" onPress={onOpenParent}>
          ↖ Open {parentName || 'that session'}
        </AddressedButton>
      )}
    </div>
  )
}
