import { useCallback, useContext } from 'react'
import { chatConnectedServerSessionAddress, chatSessionAddress } from '../../chatAddresses'
import { BridgeContext } from '../../context'
import { useRefChipServer } from './refChipServer'

/**
 * The chat's address for a session, by id, on the server the surrounding thread
 * belongs to: inside a connected server's thread an id is that server's, and
 * `?session=` would name one of this server's sessions.
 */
export function useSessionAddress(): (sessionId: string) => string | null {
  const chatRoute = useContext(BridgeContext)?.routes.chat ?? ''
  const connectionId = useRefChipServer()?.connectionId ?? null
  return useCallback(
    (sessionId: string) =>
      connectionId === null
        ? chatSessionAddress(chatRoute, sessionId)
        : chatConnectedServerSessionAddress(chatRoute, { connectionId, sessionId }),
    [chatRoute, connectionId],
  )
}
