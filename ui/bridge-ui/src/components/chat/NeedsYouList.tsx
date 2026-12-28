import { useSessionNames } from '@kayushkin/chat-core'
import { useMemo } from 'react'
import type { ChatNeedingYou } from '../../chatsNeedingYou'
import { PeerMessagesNeedingYou } from '../PeerMessageCards'
import { AddressedButton } from '../AddressedButton'
import { LooseEndRow, RemarkRow } from './ChatBriefCards'
import { SignalRequestCard } from './SignalCard'
import type { NeedsYou } from './useNeedsYou'
import { useSessionAddress } from './useSessionAddress'
import styles from './Chat.module.css'

/**
 * What needs the person, at the sidebar's width: the messages from connected
 * servers, then one block per chat, so the blocks are what the count counts. A
 * block names its chat, opens it, and holds its questions, loose ends and the
 * orchestrator's remarks with the same rows as the signals page. The notices are
 * only counted here; they are read and acknowledged on the page.
 */
export function NeedsYouList({ needsYou, onSelectSession }: {
  needsYou: NeedsYou
  /** Open the chat a block belongs to. */
  onSelectSession: (sessionId: string) => void
}) {
  const { chats, peerMessages, noticeCount } = needsYou
  const sessionName = useSessionNames(useMemo(() => chats.map(chat => chat.sessionId), [chats]))
  const sessionAddress = useSessionAddress()
  return (
    <>
      <PeerMessagesNeedingYou
        waiting={peerMessages.waiting}
        error={peerMessages.error}
        reload={peerMessages.reload}
        sessionAddress={sessionAddress}
        onSelectSession={onSelectSession}
      />
      {chats.map(chat => (
        <ChatBlock
          key={chat.sessionId}
          chat={chat}
          name={sessionName(chat.sessionId)}
          needsYou={needsYou}
          onSelectSession={onSelectSession}
        />
      ))}
      {noticeCount > 0 && (
        <p className={styles.needsYouNotices}>
          {noticeCount} {noticeCount === 1 ? 'notice' : 'notices'} to acknowledge on the signals page
        </p>
      )}
    </>
  )
}

function ChatBlock({ chat, name, needsYou, onSelectSession }: {
  chat: ChatNeedingYou
  name: string
  needsYou: NeedsYou
  onSelectSession: (sessionId: string) => void
}) {
  const address = useSessionAddress()(chat.sessionId)
  return (
    <section className={styles.needsYouChat} data-chat-needing-you={chat.sessionId}>
      <div className={styles.needsYouChatHead}>
        <AddressedButton
          href={address}
          className={styles.inboxSessionButton}
          title="Open this chat"
          onPress={() => onSelectSession(chat.sessionId)}
        >
          {name}
        </AddressedButton>
        {chat.itemCount > 1 && <span className={styles.inboxCount}>{chat.itemCount}</span>}
      </div>
      {chat.questionRequests.map(request => (
        <SignalRequestCard
          // A derived group has no request id, so it is keyed by its one signal's
          // id — never by the empty string, which every derived group shares.
          key={request.requestId || request.signals[0]?.id}
          request={request}
          compact
          onResolved={needsYou.reloadSignals}
          // A chat you are not looking at, whose agent has usually stopped: without
          // this the only way to clear it is to answer a question that no longer
          // matters. The chat pane does not pass it: there, answering IS the close.
          allowDismissWithoutAnswer
        />
      ))}
      {chat.remarks.map(remark => (
        <RemarkRow key={remark.id} remark={remark} closeRemark={needsYou.closeRemark} />
      ))}
      {chat.looseEnds.map(looseEnd => (
        <LooseEndRow
          key={looseEnd.id}
          looseEnd={looseEnd}
          answerLooseEnd={needsYou.answerLooseEnd}
          dismissLooseEnd={needsYou.dismissLooseEnd}
        />
      ))}
    </section>
  )
}
