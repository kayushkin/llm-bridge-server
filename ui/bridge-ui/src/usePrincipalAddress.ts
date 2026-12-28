import { useCallback, useContext } from 'react'
import { BridgeContext } from './context'

/** The Principals page open on one principal, or null when the host has no such page. */
export function usePrincipalAddress(): (principalID: string) => string | null {
  const route = useContext(BridgeContext)?.routes.principals ?? ''
  return useCallback((principalID: string) => (route ? `${route}?id=${encodeURIComponent(principalID)}` : null), [route])
}
