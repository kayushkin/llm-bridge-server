import { useCallback } from 'react'
import { useLocation } from 'react-router-dom'

/**
 * The address of the page being shown with some of its parameters changed, for a row
 * that opens its record by a parameter: `address({ id: 'person_000001' })`. A null
 * value takes the parameter out.
 */
export function useThisPageAddress(): (changes: Readonly<Record<string, string | null>>) => string {
  const { pathname, search } = useLocation()
  return useCallback(
    (changes) => {
      const params = new URLSearchParams(search)
      for (const [name, value] of Object.entries(changes)) {
        if (value === null) params.delete(name)
        else params.set(name, value)
      }
      const query = params.toString()
      return query ? `${pathname}?${query}` : pathname
    },
    [pathname, search],
  )
}
