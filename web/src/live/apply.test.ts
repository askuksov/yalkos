import { QueryClient, QueryObserver } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { createApplier } from './apply'
import { clientId } from './clientId'
import type { LiveEvent, LiveMessage } from './types'

let qc: QueryClient
let unsubscribe: (() => void)[]

beforeEach(() => {
  vi.useFakeTimers()
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  unsubscribe = []
})

afterEach(() => {
  unsubscribe.forEach((u) => u())
  qc.clear()
  vi.useRealTimers()
})

/** An active query (one observer) whose fetches are counted. */
function watch(queryKey: unknown[], data: unknown = {}) {
  const fn = vi.fn(() => Promise.resolve(data))
  unsubscribe.push(new QueryObserver(qc, { queryKey, queryFn: fn }).subscribe(() => {}))
  return fn
}

function ev(e: Partial<LiveEvent> & Pick<LiveEvent, 'kind' | 'id'>, id = 'e:1'): LiveMessage {
  return { type: 'event', id, event: { via: 'web', at: '2026-12-18T20:00:00.000Z', ...e } }
}

describe('createApplier', () => {
  it('issue event invalidates lists and the open issue only', async () => {
    const list = watch(['issues', 'project', 'p1'])
    const open = watch(['issue', 'YLK-1'], { issue: { id: 'i1' } })
    const other = watch(['issue', 'YLK-2'], { issue: { id: 'i2' } })
    const history = watch(['history', 'i1'])
    const otherHistory = watch(['history', 'i2'])
    const labels = watch(['labels'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)

    a.push(ev({ kind: 'issue', action: 'update', id: 'i1' }))
    await vi.advanceTimersByTimeAsync(100)
    expect(list).toHaveBeenCalledTimes(1) // batched: not yet
    await vi.advanceTimersByTimeAsync(50)
    expect(list).toHaveBeenCalledTimes(2)
    expect(open).toHaveBeenCalledTimes(2)
    expect(history).toHaveBeenCalledTimes(2)
    expect(other).toHaveBeenCalledTimes(1)
    expect(otherHistory).toHaveBeenCalledTimes(1)
    expect(labels).toHaveBeenCalledTimes(1)
    a.dispose()
  })

  it('issue event refreshes the issue pages of its project', async () => {
    // A parent page shows its sub-issues' progress and count from its own query.
    const parent = watch(['issue', 'P-1'], { issue: { id: 'parent', project: { id: 'p1' } } })
    const elsewhere = watch(['issue', 'Q-1'], { issue: { id: 'q', project: { id: 'q1' } } })
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.push(ev({ kind: 'issue', action: 'update', id: 'child', projectIds: ['p1'] }))
    await vi.advanceTimersByTimeAsync(150)
    expect(parent).toHaveBeenCalledTimes(2)
    expect(elsewhere).toHaveBeenCalledTimes(1)
    a.dispose()
  })

  it('state, milestone and project events refresh sub-issue lists and issue pages', async () => {
    for (const kind of ['state', 'milestone', 'project'] as const) {
      const children = watch(['children', 'x', 'sortOrder', 'ASC'])
      const page = watch(['issue', 'P-1'], { issue: { id: 'i1', project: { id: 'p1' } } })
      await vi.advanceTimersByTimeAsync(0)
      const a = createApplier(qc)
      a.push(ev({ kind, action: 'update', id: 'x1', projectIds: ['p1'] }))
      await vi.advanceTimersByTimeAsync(150)
      expect(children, kind).toHaveBeenCalledTimes(2)
      expect(page, kind).toHaveBeenCalledTimes(2)
      a.dispose()
      unsubscribe.forEach((u) => u())
      unsubscribe = []
      qc.clear()
    }
  })

  it('burst of 50 events → one refetch per query', async () => {
    const list = watch(['issues'])
    const open = watch(['issue', 'YLK-1'], { issue: { id: 'i1' } })
    const history = watch(['history', 'i1'])
    const attachments = watch(['attachments', 'i1'])
    const milestone = watch(['milestone', 'm1'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)

    for (let i = 0; i < 50; i++) {
      const kind = (['issue', 'comment', 'attachment', 'gitlink', 'milestone'] as const)[i % 5]
      const id = kind === 'milestone' ? 'm1' : kind === 'issue' || kind === 'gitlink' ? 'i1' : `x${i}`
      a.push(ev({ kind, action: 'update', id, issueId: kind === 'milestone' ? undefined : 'i1' }, `e:${i}`))
      await vi.advanceTimersByTimeAsync(10)
    }
    // Trailing: 150 ms after the last event (at 490 ms), not after the first.
    await vi.advanceTimersByTimeAsync(130)
    for (const fn of [list, open, history, attachments, milestone]) expect(fn).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(20)
    for (const fn of [list, open, history, attachments, milestone]) expect(fn).toHaveBeenCalledTimes(2)
    a.dispose()
  })

  it('a steady flow is applied at least once a second', async () => {
    const labels = watch(['labels'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    const calls: number[] = []
    for (let t = 0; t < 2_500; t += 100) {
      a.push(ev({ kind: 'label', action: 'update', id: 'l1' }, `e:${t}`))
      await vi.advanceTimersByTimeAsync(100)
      calls.push(labels.mock.calls.length)
    }
    // Events every 100 ms never leave a 150 ms gap; the 1 s cap applies them
    // at 1 s and 2 s, the trailing window after the last one.
    expect(calls[8]).toBe(1) // 900 ms
    expect(calls[9]).toBe(2) // 1000 ms
    expect(calls[19]).toBe(3) // 2000 ms
    await vi.advanceTimersByTimeAsync(150)
    expect(labels).toHaveBeenCalledTimes(4)
    a.dispose()
  })

  it.each([
    ['label', { kind: 'label', id: 'l1' }, ['labels', 'issues', 'issue', 'children']],
    ['comment', { kind: 'comment', id: 'c1', issueId: 'i1' }, ['history', 'attachments', 'issues', 'children']],
    ['attachment', { kind: 'attachment', id: 'a1', issueId: 'i1' }, ['history', 'attachments', 'issues', 'children']],
    ['project', { kind: 'project', id: 'p1' }, ['projects', 'project', 'browseProjects', 'issues', 'issue', 'children']],
    ['milestone', { kind: 'milestone', id: 'i1' }, ['milestones', 'milestone', 'issues', 'issue', 'children']],
    ['state', { kind: 'state', id: 's1' }, ['project', 'issues', 'stateIssueCount', 'issue', 'children']],
  ] as const)('%s event refreshes its related queries', async (_name, event, roots) => {
    const all = ['labels', 'history', 'attachments', 'issues', 'issue', 'children', 'projects', 'project', 'browseProjects', 'milestones', 'milestone', 'stateIssueCount']
    const fns = new Map(all.map((root) => [root, watch([root, 'i1'])]))
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.push(ev(event as Pick<LiveEvent, 'kind' | 'id'>))
    await vi.advanceTimersByTimeAsync(150)
    for (const [root, fn] of fns) expect(fn, root).toHaveBeenCalledTimes(roots.includes(root as never) ? 2 : 1)
    a.dispose()
  })

  it('reset invalidates every active query', async () => {
    const fns = [watch(['labels']), watch(['webhooks']), watch(['viewer']), watch(['issue', 'YLK-1'], { issue: { id: 'i1' } })]
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.push(ev({ kind: 'issue', id: 'i1' }))
    a.push({ type: 'reset' })
    await vi.advanceTimersByTimeAsync(150)
    for (const fn of fns) expect(fn).toHaveBeenCalledTimes(2)
    a.dispose()
  })

  it('access event invalidates every active query, like a reset', async () => {
    const fns = [watch(['labels']), watch(['projects']), watch(['issue', 'YLK-1'], { issue: { id: 'i1' } })]
    const changed = vi.fn()
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.onFlush(changed)
    a.push(ev({ kind: 'access', id: '' }))
    await vi.advanceTimersByTimeAsync(150)
    for (const fn of fns) expect(fn).toHaveBeenCalledTimes(2)
    expect(changed).not.toHaveBeenCalled()
    a.dispose()
  })

  it('paused applier holds until resume', async () => {
    const labels = watch(['labels'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.pause()
    a.push(ev({ kind: 'label', action: 'create', id: 'l1' }))
    await vi.advanceTimersByTimeAsync(5_000)
    expect(labels).toHaveBeenCalledTimes(1)
    a.resume()
    await vi.advanceTimersByTimeAsync(0)
    expect(labels).toHaveBeenCalledTimes(2)
    a.dispose()
  })

  it('without cached data, an issue event leaves issue pages alone', async () => {
    const page = watch(['issue', 'YLK-3'], { issue: { id: 'i3' } })
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.push(ev({ kind: 'gitlink', action: 'update', id: 'm1', milestoneId: 'm1' }))
    a.push(ev({ kind: 'issue', action: 'remove', id: 'i9' }))
    await vi.advanceTimersByTimeAsync(150)
    expect(page).toHaveBeenCalledTimes(1)
    a.dispose()
  })

  it('comment and attachment events refresh the open page of their issue', async () => {
    // The page shows whether the viewer follows the issue, which commenting changes.
    for (const kind of ['comment', 'attachment'] as const) {
      const open = watch(['issue', 'YLK-1'], { issue: { id: 'i1', project: { id: 'p1' } } })
      const other = watch(['issue', 'YLK-2'], { issue: { id: 'i2', project: { id: 'p1' } } })
      await vi.advanceTimersByTimeAsync(0)
      const a = createApplier(qc)
      a.push(ev({ kind, action: 'create', id: 'c1', issueId: 'i1' }))
      await vi.advanceTimersByTimeAsync(150)
      expect(open, kind).toHaveBeenCalledTimes(2)
      expect(other, kind).toHaveBeenCalledTimes(1)
      a.dispose()
      unsubscribe.forEach((u) => u())
      unsubscribe = []
      qc.clear()
    }
  })

  it('comment without issue id refreshes every history and attachment list', async () => {
    const h1 = watch(['history', 'i1'])
    const at = watch(['attachments', 'i2'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.push(ev({ kind: 'comment', action: 'remove', id: 'c1' }))
    await vi.advanceTimersByTimeAsync(150)
    expect(h1).toHaveBeenCalledTimes(2)
    expect(at).toHaveBeenCalledTimes(2)
    a.dispose()
  })

  it('onFlush gets the foreign events of each batch', async () => {
    const a = createApplier(qc)
    const batches: LiveEvent[][] = []
    const off = a.onFlush((events) => batches.push(events))
    const mine = ev({ kind: 'issue', id: 'i1', client: clientId })
    const theirs = ev({ kind: 'issue', id: 'i2', client: 'f'.repeat(32) })
    const mcp = ev({ kind: 'issue', id: 'i3', via: 'mcp' })
    a.push(mine)
    a.push(theirs)
    a.push(mcp)
    await vi.advanceTimersByTimeAsync(150)
    expect(batches).toEqual([[(theirs as { event: LiveEvent }).event, (mcp as { event: LiveEvent }).event]])
    a.push(mine)
    await vi.advanceTimersByTimeAsync(150)
    expect(batches).toHaveLength(1) // own changes only: nothing to tell
    off()
    a.push(theirs)
    await vi.advanceTimersByTimeAsync(150)
    expect(batches).toHaveLength(1)
    a.dispose()
  })

  it('onFlush waits for the batch refetches to finish', async () => {
    let finish!: (v: unknown) => void
    const slow = vi.fn(() => new Promise((res) => (finish = res)))
    slow.mockImplementationOnce(() => Promise.resolve({}))
    unsubscribe.push(new QueryObserver(qc, { queryKey: ['issues', 'p1'], queryFn: slow }).subscribe(() => {}))
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    const heard = vi.fn()
    a.onFlush(heard)
    a.push(ev({ kind: 'issue', id: 'i1', via: 'mcp' }))
    await vi.advanceTimersByTimeAsync(150)
    expect(slow).toHaveBeenCalledTimes(2) // refetch started, not answered
    expect(heard).not.toHaveBeenCalled()
    finish({})
    await vi.advanceTimersByTimeAsync(0)
    expect(heard).toHaveBeenCalledTimes(1)
    a.dispose()
  })

  it('onFlush still tells when a refetch fails', async () => {
    const failing = vi.fn(() => Promise.resolve({}))
    failing.mockImplementationOnce(() => Promise.resolve({}))
    unsubscribe.push(new QueryObserver(qc, { queryKey: ['issues', 'p1'], queryFn: failing }).subscribe(() => {}))
    await vi.advanceTimersByTimeAsync(0)
    failing.mockImplementation(() => Promise.reject(new Error('down')))
    const a = createApplier(qc)
    const heard = vi.fn()
    a.onFlush(heard)
    a.push(ev({ kind: 'issue', id: 'i1', via: 'mcp' }))
    await vi.advanceTimersByTimeAsync(150)
    expect(heard).toHaveBeenCalledTimes(1)
    a.dispose()
  })

  it('inbox event invalidates inbox queries without highlight', async () => {
    const inbox = watch(['inbox', true])
    const inboxAll = watch(['inbox', false])
    const count = watch(['inboxCount'])
    const issues = watch(['issues', 'project', 'p1'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    const heard = vi.fn()
    a.onFlush(heard)

    a.push(ev({ kind: 'inbox', action: 'create', id: '', userId: 'u1', issueId: 'i1', via: 'mcp' }))
    await vi.advanceTimersByTimeAsync(150)
    expect(inbox).toHaveBeenCalledTimes(2)
    expect(inboxAll).toHaveBeenCalledTimes(2)
    expect(count).toHaveBeenCalledTimes(2)
    expect(issues).toHaveBeenCalledTimes(1)
    // The foreign event is reported like any other; changes.ts ignores its kind.
    expect(heard).toHaveBeenCalledTimes(1)
    a.dispose()
  })

  it('a deleted issue refreshes the inbox and its badge, an edited one does not', async () => {
    const inbox = watch(['inbox', false])
    const count = watch(['inboxCount'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.push(ev({ kind: 'issue', action: 'update', id: 'i1', projectIds: ['p1'] }))
    await vi.advanceTimersByTimeAsync(150)
    expect(inbox).toHaveBeenCalledTimes(1)
    expect(count).toHaveBeenCalledTimes(1)
    a.push(ev({ kind: 'issue', action: 'remove', id: 'i1', projectIds: ['p1'] }, 'e:2'))
    await vi.advanceTimersByTimeAsync(150)
    expect(inbox).toHaveBeenCalledTimes(2)
    expect(count).toHaveBeenCalledTimes(2)
    a.dispose()
  })

  it('dispose drops what is pending', async () => {
    const labels = watch(['labels'])
    await vi.advanceTimersByTimeAsync(0)
    const a = createApplier(qc)
    a.push(ev({ kind: 'label', id: 'l1' }))
    a.dispose()
    await vi.advanceTimersByTimeAsync(1_000)
    expect(labels).toHaveBeenCalledTimes(1)
  })
})
