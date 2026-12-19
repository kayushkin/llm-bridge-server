import { useEffect, useState, type ComponentProps } from 'react'
import { Link, useHref } from 'react-router-dom'
import type { SessionFile } from '@kayushkin/chat-core'
import { useBridgeConfig } from '../../context'
import { sessionFileRoute } from '../../sessionFileReferences'
import { tooltip } from '../../tooltip'
import { useRefChipServer } from './refChipServer'

function useSessionFileRoute(file: SessionFile) {
  const { routes } = useBridgeConfig()
  const server = useRefChipServer()
  return sessionFileRoute(routes.chat, file, server?.connectionId ?? null)
}

export function SessionFileLink({ file, ...props }: { file: SessionFile } & Omit<ComponentProps<typeof Link>, 'to'>) {
  return <Link to={useSessionFileRoute(file)} state={{ openedFromChat: true }} {...props} />
}

export function CopySessionFileLink({ file, className }: { file: SessionFile; className: string }) {
  const href = useHref(useSessionFileRoute(file))
  const [result, setResult] = useState<'idle' | 'copied' | 'failed'>('idle')
  useEffect(() => {
    if (result !== 'copied') return
    const timer = window.setTimeout(() => setResult('idle'), 2000)
    return () => window.clearTimeout(timer)
  }, [result])

  async function copy() {
    try {
      await navigator.clipboard.writeText(new URL(href, window.location.href).href)
      setResult('copied')
    } catch {
      setResult('failed')
    }
  }

  if (result === 'failed') {
    return <a href={href} target="_blank" rel="noopener noreferrer" className={className}
      {...tooltip('Could not copy. Open the link and copy the address from your browser.')}>Open link ↗</a>
  }
  return <button type="button" className={className} onClick={copy} aria-live="polite"
    {...tooltip('Copy a link for people with access to this session')}>
    {result === 'copied' ? 'Copied' : 'Copy link'}
  </button>
}
