import type { Query, QueryClient } from '@tanstack/react-query'

import { clientId } from './clientId'
import type { LiveEvent, LiveMessage } from './types'

/** Trailing batch window: events less than this apart cause one refetch. */
const BATCH_MS = 150
/** Longest an event waits while others keep coming, from the first of a batch. */
const MAX_WAIT_MS = 1_000

export type Applier = {
  /** Takes a message from the stream; status messages are ignored. */
  push(m: LiveMessage): void
  /** Holds refetches (e.g. while a card is dragged); pauses nest. */
  pause(): void
  /** Ends one pause; when none is left, what was held is applied at once. */
  resume(): void
  /**
   * Calls listener after each applied batch, once its refetches are done, with its events from elsewhere:
   * other people, other channels, other tabs (client !== this tab's id).
   * Batches with none are not reported. Returns a function that unsubscribes.
   */
  onFlush(listener: (events: LiveEvent[]) => void): () => void
  /** Drops what is pending and stops. */
  dispose(): void
}

type Key = readonly unknown[]

/** The queries an event makes stale: key prefixes plus issue pages by issue id or by project id. */
function staleBy(
  e: LiveEvent,
  key: (...k: unknown[]) => void,
  issue: (id: string | undefined) => void,
  projects: (ids: string[] | undefined) => void,
) {
  switch (e.kind) {
    case 'issue':
      key('issues')
      issue(e.id)
      // The inbox leaves deleted issues out.
      if (e.action === 'remove') {
        key('inbox')
        key('inboxCount')
      }
      // A parent page shows its sub-issues' progress and count from its own
      // query, and a parent is always in its child's project.
      projects(e.projectIds)
      key('children')
      key('history', e.id)
      key('milestone')
      key('milestones')
      key('stateIssueCount')
      key('labelIssueCount')
      key('issueRef')
      key('paletteChildCount')
      return
    case 'comment':
    case 'attachment':
      // Without an issue id (a removed row) any open issue may show it.
      if (e.issueId) {
        // The page shows whether the viewer follows the issue: commenting
        // or being mentioned subscribes them.
        issue(e.issueId)
        key('history', e.issueId)
        key('attachments', e.issueId)
      } else {
        key('history')
        key('attachments')
      }
      key('issues') // comment counts
      key('children') // sub-issue lists
      return
    case 'gitlink':
      if (e.issueId) {
        issue(e.issueId)
        key('history', e.issueId)
      }
      if (e.milestoneId) key('milestone', e.milestoneId)
      return
    case 'label':
      key('labels')
      key('issues')
      key('issue')
      key('children')
      return
    case 'milestone':
      key('milestones')
      key('milestone', e.id)
      key('issues')
      key('issue')
      key('children')
      return
    case 'state':
      key('project')
      key('issues')
      key('stateIssueCount')
      key('issue')
      key('children')
      return
    case 'inbox':
      key('inbox')
      key('inboxCount')
      return
    case 'project':
      key('projects')
      key('project')
      key('browseProjects')
      key('issues')
      // Issue pages and sub-issue rows show whether the project is archived.
      key('issue')
      key('children')
      return
  }
}

type IssuePageData = { issue?: { id?: string; project?: { id?: string } } } | undefined

/** Issue id of an ['issue', identifier] query's data (IssuePageQuery). */
function issueIdOf(q: Query): string | undefined {
  return (q.state.data as IssuePageData)?.issue?.id
}

/** Project id of an ['issue', identifier] query's data (IssuePageQuery). */
function projectIdOf(q: Query): string | undefined {
  return (q.state.data as IssuePageData)?.issue?.project?.id
}

/** Invalidates what batch makes stale, each query once; resolves when their refetches are done. */
function invalidate(qc: QueryClient, batch: LiveEvent[]): Promise<unknown> {
  const done: Promise<unknown>[] = []
  const keys = new Map<string, Key>()
  const issueIds = new Set<string>()
  const projectIds = new Set<string>()
  for (const e of batch) {
    staleBy(
      e,
      (...k) => keys.set(JSON.stringify(k), k),
      (id) => id && issueIds.add(id),
      (ids) => ids?.forEach((id) => projectIds.add(id)),
    )
  }
  const list = [...keys.values()]
  // A key under a shorter one in the batch is refreshed by that one.
  const covered = (k: Key) => list.some((p) => p.length < k.length && p.every((v, i) => v === k[i]))
  for (const k of list) {
    if (!covered(k)) done.push(qc.invalidateQueries({ queryKey: k }))
  }
  // Issue pages are keyed by identifier: match the issue or project id in
  // their data. A page not loaded yet has nothing to refresh.
  if ((issueIds.size > 0 || projectIds.size > 0) && !keys.has(JSON.stringify(['issue']))) {
    done.push(
      qc.invalidateQueries({
        queryKey: ['issue'],
        predicate: (q) => issueIds.has(issueIdOf(q) ?? '') || projectIds.has(projectIdOf(q) ?? ''),
      }),
    )
  }
  return Promise.allSettled(done)
}

/**
 * Turns live messages into query invalidations, batched: applied 150 ms after
 * the last message, but no later than 1 s after the first one held, so a
 * steady flow still applies. Invalidation
 * refetches active queries and marks the rest stale. A reset, or an access
 * event, invalidates everything. Events this tab caused still invalidate, since another change
 * may have landed in between, but are not reported to onFlush listeners.
 */
export function createApplier(qc: QueryClient, opts: { delayMs?: number; maxWaitMs?: number } = {}): Applier {
  const delay = opts.delayMs ?? BATCH_MS
  const maxWait = opts.maxWaitMs ?? MAX_WAIT_MS
  const listeners = new Set<(events: LiveEvent[]) => void>()
  let events: LiveEvent[] = []
  let reset = false
  let paused = 0
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | null = null
  // When the first message of the pending batch came; null with none.
  let firstAt: number | null = null

  const flush = () => {
    if (timer !== null) clearTimeout(timer)
    timer = null
    if (paused > 0 || disposed || (!reset && events.length === 0)) return
    const batch = events
    const refetched = reset ? qc.invalidateQueries() : invalidate(qc, batch)
    events = []
    reset = false
    firstAt = null
    const foreign = batch.filter((e) => e.client !== clientId)
    // Listeners hear of a batch once its refetches are done, so that what
    // they highlight shows the new data.
    if (foreign.length > 0) {
      void Promise.allSettled([refetched]).then(() => {
        if (!disposed) listeners.forEach((l) => l(foreign))
      })
    }
  }

  return {
    push(m) {
      if (disposed || m.type === 'status') return
      // An access event means what this user sees may have changed: reload it all.
      if (m.type === 'reset' || m.event.kind === 'access') reset = true
      else events.push(m.event)
      const at = Date.now()
      firstAt ??= at
      if (paused > 0) return
      if (timer !== null) clearTimeout(timer)
      timer = setTimeout(flush, Math.max(0, Math.min(delay, firstAt + maxWait - at)))
    },
    pause() {
      paused++
    },
    resume() {
      if (paused === 0) return
      paused--
      if (paused === 0) flush()
    },
    onFlush(listener) {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    dispose() {
      disposed = true
      if (timer !== null) clearTimeout(timer)
      timer = null
      events = []
      reset = false
      firstAt = null
      listeners.clear()
    },
  }
}
