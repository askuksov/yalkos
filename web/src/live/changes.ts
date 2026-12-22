import { useSyncExternalStore } from 'react'

import { clientId } from './clientId'
import type { LiveEvent } from './types'

/** How long a card or row stays highlighted after a change from elsewhere. */
export const FLASH_MS = 1_500

/** The last change to an issue made by someone or something else. */
export type ForeignChange = { name?: string; via: string; at: number }

const changes = new Map<string, ForeignChange>()
const flashing = new Set<string>()
const timers = new Map<string, ReturnType<typeof setTimeout>>()
// Per issue, so that a change re-renders only what shows that issue.
const subscribers = new Map<string, Set<() => void>>()

function notify(issueId: string) {
  subscribers.get(issueId)?.forEach((l) => l())
}

function subscribe(issueId: string, listener: () => void): () => void {
  let set = subscribers.get(issueId)
  if (!set) subscribers.set(issueId, (set = new Set()))
  set.add(listener)
  return () => {
    set.delete(listener)
    if (set.size === 0) subscribers.delete(issueId)
  }
}

/** The issue an event is about; kinds that are not part of an issue have none. */
function issueOf(e: LiveEvent): string | undefined {
  switch (e.kind) {
    case 'issue':
      return e.id
    case 'comment':
    case 'attachment':
    case 'gitlink':
      return e.issueId
    case 'inbox':
      // Seen in the inbox, never flashed on the board.
      return undefined
    default:
      return undefined
  }
}

/**
 * Notes a change made by someone or something else: the issue flashes for
 * FLASH_MS and keeps who/how/when for the issue page. A change this tab
 * made (same client id) is ignored.
 */
export function markForeign(e: LiveEvent): void {
  if (e.client === clientId) return
  const id = issueOf(e)
  if (!id) return
  changes.set(id, { name: e.actorName, via: e.via, at: Date.now() })
  flashing.add(id)
  clearTimeout(timers.get(id))
  timers.set(
    id,
    setTimeout(() => {
      timers.delete(id)
      flashing.delete(id)
      notify(id)
    }, FLASH_MS),
  )
  notify(id)
}

/** True for FLASH_MS after another party changed the issue. */
export function useFlash(issueId: string): boolean {
  return useSyncExternalStore(
    (l) => subscribe(issueId, l),
    () => flashing.has(issueId),
  )
}

/** The last change to the issue from elsewhere, kept until the app is reloaded. */
export function useLastForeignChange(issueId: string): ForeignChange | undefined {
  return useSyncExternalStore(
    (l) => subscribe(issueId, l),
    () => changes.get(issueId),
  )
}

/** Forgets everything; for tests. */
export function resetChanges(): void {
  timers.forEach((t) => clearTimeout(t))
  timers.clear()
  changes.clear()
  flashing.clear()
}
