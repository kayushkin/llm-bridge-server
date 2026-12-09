// The newest deploy of each repo, from repo-store's ledger
// (`GET {reposBasePath}/deployments/latest`), for the commit chip, which
// says "not live" when a pushed commit has waited an hour for one. A reply can
// hold a dozen commit chips, so one read serves them all for a minute.

import { useContext, useEffect, useState } from 'react'
import type { Deployment } from '@kayushkin/repo-store-types'
import { BridgeContext } from './context'
import type { FetchFn } from './types'

/** How long one read of the ledger serves every commit chip. */
const LEDGER_MAX_AGE_MILLISECONDS = 60_000

interface LedgerRead {
  startedAt: number
  answer: Promise<Deployment[]>
}

// Per fetch function, then per base path: a connected server's config carries
// its own of both, and its ledger is not this server's.
const ledgerReads = new WeakMap<FetchFn, Map<string, LedgerRead>>()

async function readLedger(fetchFn: FetchFn, reposBasePath: string): Promise<Deployment[]> {
  const path = `${reposBasePath}/deployments/latest`
  const response = await fetchFn(path)
  if (!response.ok) throw new Error(`GET ${path} answered ${response.status}`)
  return (await response.json()) as Deployment[]
}

function latestDeployments(fetchFn: FetchFn, reposBasePath: string): Promise<Deployment[]> {
  let byPath = ledgerReads.get(fetchFn)
  if (!byPath) {
    byPath = new Map()
    ledgerReads.set(fetchFn, byPath)
  }
  const held = byPath.get(reposBasePath)
  if (held && Date.now() - held.startedAt < LEDGER_MAX_AGE_MILLISECONDS) return held.answer
  const read: LedgerRead = { startedAt: Date.now(), answer: readLedger(fetchFn, reposBasePath) }
  byPath.set(reposBasePath, read)
  // A failed read is not kept, so the next chip to mount asks again.
  read.answer.catch(() => {
    if (byPath.get(reposBasePath) === read) byPath.delete(reposBasePath)
  })
  return read.answer
}

/** The ledger's row for one repo, or null when the repo was never deployed. */
export function latestDeployOfRepo(deployments: readonly Deployment[], repoId: number): Deployment | null {
  return deployments.find((deployment) => deployment.repo_id === repoId) ?? null
}

/** What a commit chip knows of its repo's newest deploy: the deploy, null when
 *  the repo was never deployed, or undefined while the ledger is unread or
 *  this host has no repo-store. `error` says why a read failed. */
export interface RepoDeployRead {
  deploy: Deployment | null | undefined
  error: string | null
}

export function useLatestDeployOfRepo(repoId: number, enabled = true): RepoDeployRead {
  const config = useContext(BridgeContext)
  const fetchFn = config?.fetch
  const reposBasePath = config?.reposBasePath ?? ''
  const [read, setRead] = useState<RepoDeployRead>({ deploy: undefined, error: null })

  useEffect(() => {
    if (!enabled || !fetchFn || reposBasePath === '') {
      setRead({ deploy: undefined, error: null })
      return
    }
    let live = true
    latestDeployments(fetchFn, reposBasePath).then(
      (deployments) => {
        if (live) setRead({ deploy: latestDeployOfRepo(deployments, repoId), error: null })
      },
      (failure: unknown) => {
        if (live) setRead({ deploy: undefined, error: failure instanceof Error ? failure.message : String(failure) })
      },
    )
    return () => {
      live = false
    }
  }, [enabled, fetchFn, reposBasePath, repoId])

  return read
}
