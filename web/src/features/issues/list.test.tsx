import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../../api/client'
import { markForeign, resetChanges } from '../../live/changes'
import { conn, issueRow, owner, project, signedInAs, stateOf } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
  resetChanges()
})

type Vars = Record<string, unknown> | undefined
const stateEq = (v: Vars) => ((v?.filter as { state?: { eq?: string } })?.state?.eq ?? '') as string

/** Groups by state id → rows; every other state is empty. */
function withGroups(rows: Record<string, ReturnType<typeof issueRow>[]>, totals: Record<string, number> = {}, extra = {}) {
  return {
    ...signedInAs(owner),
    IssueCount: () => ({ issues: { totalCount: Object.values(rows).flat().length } }),
    IssueGroup: (v: Vars) => conn(rows[stateEq(v)] ?? [], { total: totals[stateEq(v)] }),
    ...extra,
  }
}

const todo = (n: number, over = {}) => issueRow(n, { state: stateOf('s-todo'), ...over })

describe('issue list', () => {
  it('renders one group per state with counts', async () => {
    serve(withGroups({ 's-todo': [todo(1), todo(2)] }))
    const { unmount } = renderAt('/p/YLK')
    expect(await screen.findByRole('button', { name: 'Todo 2' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Done 0' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Issue 1/ })).toHaveAttribute('href', '/issue/YLK-1')
    unmount()

    renderAt('/p/YLK?priority=0')
    expect(await screen.findByRole('button', { name: 'Todo 2' })).toBeInTheDocument()
    await waitFor(() => expect(callsOf('IssueGroup').length).toBeGreaterThanOrEqual(10))
    expect(screen.queryByRole('button', { name: 'Done 0' })).not.toBeInTheDocument()
  })

  it('foreign change flashes the row', async () => {
    serve(withGroups({ 's-todo': [todo(1), todo(2)] }))
    renderAt('/p/YLK')
    await screen.findByText('Issue 2')
    const rowOf = (n: number) => screen.getByRole('link', { name: new RegExp(`Issue ${n}\\b`) }).closest('[data-row-id]')!
    expect(rowOf(1).className).not.toMatch(/flash/)
    vi.useFakeTimers()
    act(() => markForeign({ kind: 'comment', action: 'create', id: 'c1', issueId: 'i1', via: 'web', actorName: 'Oleksandr', at: '2026-12-19T10:00:00.000Z' }))
    expect(rowOf(1).className).toMatch(/flash/)
    expect(rowOf(2).className).not.toMatch(/flash/)
    act(() => vi.advanceTimersByTime(1500))
    expect(rowOf(1).className).not.toMatch(/flash/)
    vi.useRealTimers()
  })

  it('shows issues created while the project was empty', async () => {
    let rows: ReturnType<typeof issueRow>[] = []
    serve({ ...withGroups({}), IssueGroup: (v: Vars) => conn(stateEq(v) === 's-todo' ? rows : []) })
    const { client } = renderAt('/p/YLK')
    expect(await screen.findByText('No issues yet')).toBeInTheDocument()
    rows = [todo(1)]
    await client.invalidateQueries({ queryKey: ['issues'] })
    expect(await screen.findByText('Issue 1')).toBeInTheDocument()
    expect(screen.queryByText('No issues yet')).not.toBeInTheDocument()
  })

  it('collapses Canceled and large Done by default', async () => {
    const done = Array.from({ length: 11 }, (_, i) => issueRow(20 + i, { state: stateOf('s-done') }))
    const canceled = [issueRow(40, { state: stateOf('s-canceled') })]
    serve(withGroups({ 's-todo': [todo(1)], 's-done': done, 's-canceled': canceled }))
    renderAt('/p/YLK')
    expect(await screen.findByRole('button', { name: 'Todo 1' })).toHaveAttribute('aria-expanded', 'true')
    expect(await screen.findByRole('button', { name: 'Done 11' })).toHaveAttribute('aria-expanded', 'false')
    expect(await screen.findByRole('button', { name: 'Canceled 1' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Issue 40')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Canceled 1' }))
    expect(await screen.findByText('Issue 40')).toBeInTheDocument()
  })

  it('loads more with Show more', async () => {
    serve({
      ...withGroups({}),
      IssueGroup: (v: Vars) => {
        if (stateEq(v) !== 's-todo') return conn([])
        return v?.after === 'c1' ? conn([todo(3)], { total: 3 }) : conn([todo(1), todo(2)], { total: 3, next: 'c1' })
      },
    })
    renderAt('/p/YLK')
    await userEvent.click(await screen.findByRole('button', { name: 'Show more' }))
    expect(await screen.findByText('Issue 3')).toBeInTheDocument()
    expect(callsOf('IssueGroup').some((v) => v.after === 'c1' && v.first === 50)).toBe(true)
  })

  it('expands sub-issues in nested mode', async () => {
    const parent = todo(1, { subIssueProgress: { completed: 1, total: 2 } })
    serve(
      withGroups({ 's-todo': [parent] }, {}, {
        IssueChildren: (v: Vars) => {
          expect(v?.id).toBe('i1')
          return { issue: { id: 'i1', children: { nodes: [todo(5, { parent: { id: 'i1', identifier: 'YLK-1' } }), issueRow(6, { state: stateOf('s-done') })] } } }
        },
      }),
    )
    renderAt('/p/YLK')
    expect(await screen.findByText('1/2')).toBeInTheDocument()
    // Nested (default) lists issues whose parent is in another state group, or absent.
    expect(callsOf('IssueGroup').every((v) => {
      const f = v.filter as { parent?: unknown; state?: { eq?: string }; parentState?: { neq?: string } }
      return f.parent === undefined && f.state?.eq !== undefined && f.parentState?.neq === f.state.eq
    })).toBe(true)
    await userEvent.click(screen.getByRole('button', { name: 'Show sub-issues of YLK-1' }))
    expect(await screen.findByText('Issue 5')).toBeInTheDocument()
    expect(screen.getByText('Issue 6')).toBeInTheDocument()
  })

  it('shows the parent badge on a top-level sub-issue in nested mode', async () => {
    const parent = issueRow(1, { state: stateOf('s-done'), subIssueProgress: { completed: 0, total: 1 } })
    const child = todo(5, { parent: { id: 'i1', identifier: 'YLK-1' } })
    serve(
      withGroups({ 's-todo': [child], 's-done': [parent] }, {}, {
        IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [child] } } }),
      }),
    )
    renderAt('/p/YLK')
    expect(await screen.findByText('Issue 5')).toBeInTheDocument()
    // A top-level row with a parent: its parent sits in another state group.
    const badge = screen.getByTitle('Sub-issue of YLK-1')
    expect(badge).toHaveTextContent('YLK-1')
    // Under the expanded parent the same issue shows no badge.
    await userEvent.click(screen.getByRole('button', { name: 'Show sub-issues of YLK-1' }))
    await waitFor(() => expect(screen.getAllByText('Issue 5')).toHaveLength(2))
    expect(screen.getAllByTitle('Sub-issue of YLK-1')).toHaveLength(1)
  })

  it('counts an issue once for the palette when nested mode renders it twice', async () => {
    const parent = issueRow(1, { state: stateOf('s-done'), subIssueProgress: { completed: 0, total: 1 } })
    const child = todo(5, { parent: { id: 'i1', identifier: 'YLK-1' } })
    serve(
      withGroups({ 's-todo': [child], 's-done': [parent] }, {}, {
        IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [child] } } }),
      }),
    )
    renderAt('/p/YLK')
    await screen.findByText('Issue 5')
    await userEvent.click(screen.getByRole('button', { name: 'Show sub-issues of YLK-1' }))
    await waitFor(() => expect(screen.getAllByText('Issue 5')).toHaveLength(2))
    // The first row is the top-level child; check it, then open the palette.
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    await screen.findByRole('toolbar', { name: '1 selected' })
    fireEvent.keyDown(document.body, { key: 'k', code: 'KeyK', ctrlKey: true })
    const dialog = await screen.findByRole('dialog', { name: 'Command palette' })
    await userEvent.click(await within(dialog).findByRole('option', { name: 'Delete' }))
    expect(await within(dialog).findByRole('option', { name: 'Delete 1 issue' })).toBeInTheDocument()
    expect(within(dialog).queryByRole('option', { name: 'Delete 2 issues' })).not.toBeInTheDocument()
  })

  it('moves J past the second copy of an issue that nested mode renders twice', async () => {
    const parent = issueRow(1, { state: stateOf('s-done'), subIssueProgress: { completed: 0, total: 1 } })
    const child = todo(5, { parent: { id: 'i1', identifier: 'YLK-1' } })
    const after = issueRow(7, { state: stateOf('s-done') })
    serve(
      withGroups({ 's-todo': [child], 's-done': [parent, after] }, {}, {
        IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [child] } } }),
      }),
    )
    renderAt('/p/YLK')
    await screen.findByText('Issue 7')
    await userEvent.click(screen.getByRole('button', { name: 'Show sub-issues of YLK-1' }))
    await waitFor(() => expect(screen.getAllByText('Issue 5')).toHaveLength(2))
    const row = (n: number) => screen.getByRole('link', { name: new RegExp(`Issue ${n}\\b`) }).closest('[data-row-id]')
    // Rows: Issue 5 (Todo), Issue 1, Issue 5 (under Issue 1), Issue 7 (Done). Start at the parent.
    await userEvent.hover(row(1) as HTMLElement)
    expect(row(1)).toHaveAttribute('aria-selected', 'true')
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    expect(row(7)).toHaveAttribute('aria-selected', 'true')
    // And back up through the copy under the parent to the parent.
    fireEvent.keyDown(document.body, { key: 'k', code: 'KeyK' })
    fireEvent.keyDown(document.body, { key: 'k', code: 'KeyK' })
    expect(row(1)).toHaveAttribute('aria-selected', 'true')
  })

  it('lists matching sub-issues flat when a filter is active and on My issues', async () => {
    const child = todo(5, { parent: { id: 'i1', identifier: 'YLK-1' } })
    serve(withGroups({ 's-todo': [child] }))
    const { unmount } = renderAt('/p/YLK?q=session')
    expect(await screen.findByText('Issue 5')).toBeInTheDocument()
    expect(callsOf('IssueGroup').every((v) => (v.filter as { parent?: unknown }).parent === undefined)).toBe(true)
    expect(callsOf('IssueGroup').every((v) => (v.filter as { parentState?: unknown }).parentState === undefined)).toBe(true)
    // Flat rows show their parent.
    expect(screen.getByTitle('Sub-issue of YLK-1')).toBeInTheDocument()
    unmount()

    mocked.mockReset()
    serve({ ...signedInAs(owner), IssueGroup: (v: Vars) => conn((v?.filter as { stateType?: { eq?: string } } | undefined)?.stateType?.eq === 'UNSTARTED' ? [child] : []) })
    renderAt('/my-issues')
    expect(await screen.findByText('Issue 5')).toBeInTheDocument()
    expect(callsOf('IssueGroup').every((v) => (v.filter as { parent?: unknown }).parent === undefined)).toBe(true)
    expect(callsOf('IssueGroup').every((v) => (v.filter as { parentState?: unknown }).parentState === undefined)).toBe(true)
  })

  it('moves selection with J and K and opens with Enter', async () => {
    serve(withGroups({ 's-todo': [todo(1), todo(2)] }))
    renderAt('/p/YLK')
    await screen.findByText('Issue 2')
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'k', code: 'KeyK' })
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    expect(screen.getByRole('link', { name: /Issue 2/ }).closest('[data-row-id]')).toHaveAttribute('aria-selected', 'true')
    fireEvent.keyDown(document.body, { key: 'Enter', code: 'Enter' })
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/issue/YLK-2'))
  })

  it('keeps scroll position and selection when coming back from an issue', async () => {
    serve(withGroups({ 's-todo': [todo(1), todo(2), todo(3)] }))
    const { router } = renderAt('/p/YLK')
    await screen.findByText('Issue 3')
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    const main = screen.getByRole('main')
    main.scrollTop = 120
    fireEvent.keyDown(document.body, { key: 'Enter', code: 'Enter' })
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/issue/YLK-2'))
    main.scrollTop = 0
    await router.navigate(-1)
    await screen.findByText('Issue 3')
    await waitFor(() => expect(screen.getByRole('link', { name: /Issue 2/ }).closest('[data-row-id]')).toHaveAttribute('aria-selected', 'true'))
    await waitFor(() => expect(screen.getByRole('main').scrollTop).toBe(120))
  })

  it('bulk-sets priority for checked issues', async () => {
    serve(
      withGroups({ 's-todo': [todo(1), todo(2), todo(3)] }, {}, {
        UpdateIssue: (v: Vars) => ({ updateIssue: { ...todo(Number(String(v?.id).slice(1))), priority: 2 } }),
      }),
    )
    renderAt('/p/YLK')
    await screen.findByText('Issue 3')
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    const bar = await screen.findByRole('toolbar', { name: '2 selected' })
    await userEvent.click(within(bar).getByRole('button', { name: 'Priority' }))
    await userEvent.click(screen.getByRole('option', { name: 'High' }))
    await waitFor(() => expect(callsOf('UpdateIssue')).toHaveLength(2))
    expect(callsOf('UpdateIssue').map((v) => v.id).sort()).toEqual(['i1', 'i2'])
    expect(callsOf('UpdateIssue').every((v) => (v.input as { priority: number }).priority === 2)).toBe(true)
  })

  it('refreshes the list after a late deletion when another toolbar deletion failed', async () => {
    const late = deferred<{ deleteIssue: boolean }>()
    serve(
      withGroups({ 's-todo': [todo(1), todo(2)] }, {}, {
        DeleteIssue: (v: Vars) => {
          if (v?.id === 'i1') throw new GraphQLRequestError('INTERNAL_ERROR', 'boom')
          return late.promise
        },
      }),
    )
    renderAt('/p/YLK')
    await screen.findByText('Issue 2')
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    const bar = await screen.findByRole('toolbar', { name: '2 selected' })
    await userEvent.click(within(bar).getByRole('button', { name: 'Delete' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete issues' })
    const before = callsOf('IssueGroup').length
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(callsOf('DeleteIssue')).toHaveLength(2))
    expect(callsOf('IssueGroup')).toHaveLength(before)

    late.resolve({ deleteIssue: true })
    expect(await screen.findByRole('alert')).toHaveTextContent('Something went wrong on the server. Try again.')
    expect(screen.queryByText('2 issues deleted')).not.toBeInTheDocument()
    await waitFor(() => expect(callsOf('IssueGroup').length).toBeGreaterThan(before))
  })

  async function confirmToolbarDelete(deleteIssue: (v: Vars) => unknown) {
    serve(withGroups({ 's-todo': [todo(1), todo(2)] }, {}, { DeleteIssue: deleteIssue }))
    renderAt('/p/YLK')
    await screen.findByText('Issue 2')
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    const bar = await screen.findByRole('toolbar', { name: '2 selected' })
    await userEvent.click(within(bar).getByRole('button', { name: 'Delete' }))
    return screen.findByRole('dialog', { name: 'Delete issues' })
  }

  it('keeps only the issue left checked after a partial failure and retries it alone', async () => {
    let failOnce = true
    const dialog = await confirmToolbarDelete((v) => {
      if (v?.id === 'i1' && failOnce) {
        failOnce = false
        throw new GraphQLRequestError('INTERNAL_ERROR', 'boom')
      }
      return { deleteIssue: true }
    })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(await screen.findByRole('toolbar', { name: '1 selected' })).toBeInTheDocument()
    expect(within(dialog).getByText(/1 issue/)).toBeInTheDocument()

    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('1 issue deleted')).toBeInTheDocument()
    expect(callsOf('DeleteIssue').map((v) => v.id).sort()).toEqual(['i1', 'i1', 'i2'])
    await waitFor(() => expect(screen.queryByRole('toolbar')).not.toBeInTheDocument())
  })

  it('counts a retry answered with NOT_FOUND as deleted: the timed-out first attempt went through', async () => {
    let first = true
    const dialog = await confirmToolbarDelete((v) => {
      if (v?.id === 'i1') {
        if (first) {
          first = false
          throw new GraphQLRequestError('TIMEOUT', 'Request timed out')
        }
        throw new GraphQLRequestError('NOT_FOUND', 'Issue not found')
      }
      return { deleteIssue: true }
    })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('The server took too long to answer. Try again.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('1 issue deleted')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('toolbar')).not.toBeInTheDocument())
  })

  it('sends each toolbar deletion once for two confirmations in the same tick', async () => {
    const late = deferred<{ deleteIssue: boolean }>()
    const dialog = await confirmToolbarDelete(() => late.promise)
    const confirm = within(dialog).getByRole('button', { name: 'Delete' })
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    await waitFor(() => expect(callsOf('DeleteIssue')).toHaveLength(2))
    late.resolve({ deleteIssue: true })
    expect(await screen.findByText('2 issues deleted')).toBeInTheDocument()
    expect(callsOf('DeleteIssue')).toHaveLength(2)
  })

  it('shows archived banner and no create button', async () => {
    const archived = project({ archivedAt: '2026-10-30T10:00:00Z' })
    serve({ ...withGroups({ 's-todo': [todo(1)] }), ...signedInAs(owner, [archived]) , IssueGroup: (v: Vars) => conn(stateEq(v) === 's-todo' ? [todo(1)] : []) })
    renderAt('/p/YLK')
    expect(await screen.findByText('This project is archived')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Unarchive' })).toBeInTheDocument()
    // The sidebar's global "New issue" stays; the project page offers no create.
    expect(within(screen.getByRole('main')).queryByRole('button', { name: /Create issue/ })).not.toBeInTheDocument()
    await screen.findByText('Issue 1')
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ' })
    fireEvent.keyDown(document.body, { key: 'x', code: 'KeyX' })
    expect(screen.queryByRole('toolbar')).not.toBeInTheDocument()
  })

  it('groups My issues by state type for the viewer', async () => {
    serve({
      ...signedInAs(owner),
      IssueGroup: (v: Vars) => {
        const f = v?.filter as { assignee?: { isMe?: boolean }; stateType?: { eq?: string } }
        expect(f.assignee).toEqual({ isMe: true })
        return conn(f.stateType?.eq === 'STARTED' ? [issueRow(7, { state: stateOf('s-progress') })] : [])
      },
    })
    renderAt('/my-issues')
    expect(await screen.findByRole('button', { name: 'Started 1' })).toBeInTheDocument()
    expect(await screen.findByText('Issue 7')).toBeInTheDocument()
  })
  describe('state and milestone for checked issues', () => {
    const key = (k: string, extra = {}) => fireEvent.keyDown(document.body, { key: k, code: `Key${k.toUpperCase()}`, ...extra })
    const ops = { id: 'p2', key: 'OPS', name: 'Operations' }
    const checkTwo = async (second: ReturnType<typeof issueRow>) => {
      serve({
        ...signedInAs(owner, [project(), project(ops)]),
        IssueGroup: (v: Vars) => conn((v?.filter as { stateType?: { eq?: string } } | undefined)?.stateType?.eq === 'UNSTARTED' ? [todo(1), second] : []),
      })
      renderAt('/my-issues')
      await screen.findByText('Issue 2')
      key('j')
      key('x')
      key('j')
      key('x')
      await screen.findByRole('toolbar', { name: '2 selected' })
    }
    const fromOps = () => todo(2, { project: { id: 'p2', key: 'OPS', archivedAt: null } })

    it('hides state and milestone in the palette for issues from different projects', async () => {
      await checkTwo(fromOps())
      key('k', { ctrlKey: true })
      const dialog = await screen.findByRole('dialog', { name: 'Command palette' })
      expect(await within(dialog).findByRole('option', { name: 'Assign to…' })).toBeInTheDocument()
      expect(within(dialog).getByRole('option', { name: 'Set priority…' })).toBeInTheDocument()
      expect(within(dialog).queryByRole('option', { name: 'Change state…' })).not.toBeInTheDocument()
      expect(within(dialog).queryByRole('option', { name: 'Set milestone…' })).not.toBeInTheDocument()
    })

    it('ignores S and M for issues from different projects', async () => {
      await checkTwo(fromOps())
      key('s')
      key('m')
      expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
      // Other shortcuts still work for the same selection.
      key('p')
      expect(await screen.findByRole('dialog', { name: 'Command palette' })).toBeInTheDocument()
    })

    it('offers state and milestone in the palette for issues from one project', async () => {
      await checkTwo(todo(2))
      key('k', { ctrlKey: true })
      const dialog = await screen.findByRole('dialog', { name: 'Command palette' })
      expect(await within(dialog).findByRole('option', { name: 'Change state…' })).toBeInTheDocument()
      expect(within(dialog).getByRole('option', { name: 'Set milestone…' })).toBeInTheDocument()
    })

    it('opens the state page with S for issues from one project', async () => {
      await checkTwo(todo(2))
      key('s')
      const dialog = await screen.findByRole('dialog', { name: 'Command palette' })
      expect(await within(dialog).findByRole('option', { name: 'Done' })).toBeInTheDocument()
    })
  })
})
