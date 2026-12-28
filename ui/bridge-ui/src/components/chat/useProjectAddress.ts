import { useCallback, useContext } from 'react'
import { chatProjectAddress } from '../../chatAddresses'
import { BridgeContext } from '../../context'

/** The chat's address for a project's page, or for the list of projects with null. */
export function useProjectAddress(): (projectId: string | null) => string | null {
  const chatRoute = useContext(BridgeContext)?.routes.chat ?? ''
  return useCallback((projectId: string | null) => chatProjectAddress(chatRoute, projectId), [chatRoute])
}
