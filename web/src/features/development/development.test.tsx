import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { comment, labelsData, milestone, owner, pageIssue, signedInAs, timeline } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, mocked, serve } from '../../test/serve'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

afterEach(() => {
  vi.restoreAllMocks()
})

type Vars = Record<string, unknown> | undefined

function item(over: Record<string, unknown> = {}) {
  return {
    id: 'g1', kind: 'PULL_REQUEST', repository: 'acme/app', repositoryUrl: 'https://forgejo.test/acme/app', title: 'Link commits',
    branch: 'ylk-1-links', sha: 'bbbbbbbbbb', number: 70, state: 'MERGED', url: 'https://forgejo.test/acme/app/pulls/70',
    at: '2026-12-03T19:20:00Z', ci: null as { status: string; url: string } | null,
    ...over,
  }
}

const branch = (over: Record<string, unknown> = {}) =>
  item({ id: 'g2', kind: 'BRANCH', title: 'ylk-1-links', sha: 'bbbbbbbbbb', number: null, state: null, url: 'https://forgejo.test/acme/app/src/branch/ylk-1-links', ...over })
const commit = (n: number, over: Record<string, unknown> = {}) =>
  item({
    id: `c${n}`, kind: 'COMMIT', title: `Commit ${n}`, branch: null, sha: `${n}f2a1c0d9e`.padEnd(10, '0'), number: null, state: null,
    url: `https://forgejo.test/acme/app/commit/${n}`, at: new Date(2026, 11, 3, 10, n).toISOString(), ...over,
  })

function handlers(issue = pageIssue(1), extra = {}) {
  return {
    ...signedInAs(owner),
    Labels: () => labelsData(),
    Limits: () => ({ limits: { maxUploadMb: 25 } }),
    Milestones: () => ({ project: { id: 'p1', milestones: [milestone(1)] } }),
    IssuePage: () => ({ issue }),
    IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [] } } }),
    IssueTimeline: () => timeline([]),
    IssueAttachments: () => ({ issue: { id: 'i1', attachments: [] } }),
    ...extra,
  }
}

async function development() {
  renderAt('/issue/YLK-1')
  return screen.findByRole('region', { name: 'Development' })
}

describe('development block', () => {
  it('shows pull requests, branches and commits in order with CI', async () => {
    serve(handlers(pageIssue(1, {
      development: [
        item({ ci: { status: 'FAILED', url: 'https://forgejo.test/acme/app/actions/runs/9' } }),
        branch(),
        commit(1, { title: 'Parse mentions', sha: '3f2a1c0d9e', at: new Date(2026, 11, 3, 21, 10).toISOString(), ci: { status: 'PASSED', url: 'https://forgejo.test/run/1' } }),
      ],
    })))
    const block = await development()
    const rows = within(block).getAllByRole('listitem')
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringMatching(/^#70 Link commits.*Merged/),
      expect.stringContaining('ylk-1-links'),
      expect.stringMatching(/^3f2a1c0 Parse mentions.*2026-12-03 21:10/),
    ])
    const pr = within(rows[0]).getByRole('link', { name: '#70 Link commits' })
    expect(pr).toHaveAttribute('href', 'https://forgejo.test/acme/app/pulls/70')
    expect(pr).toHaveAttribute('target', '_blank')
    expect(pr).toHaveAttribute('rel', 'noopener noreferrer')
    expect(within(rows[0]).getByRole('link', { name: 'CI failed' })).toHaveAttribute('href', 'https://forgejo.test/acme/app/actions/runs/9')
    expect(within(rows[2]).getByRole('link', { name: 'CI passed' })).toBeInTheDocument()
    expect(within(rows[1]).queryByRole('link', { name: /^CI/ })).not.toBeInTheDocument()
    expect(within(block).queryByText('acme/app')).not.toBeInTheDocument()
  })

  it('shows the repository only for several repositories', async () => {
    serve(handlers(pageIssue(1, { development: [item(), commit(1, { repository: 'acme/web', repositoryUrl: 'https://forgejo.test/acme/web' })] })))
    const block = await development()
    expect(within(block).getByText('acme/app')).toBeInTheDocument()
    expect(within(block).getByText('acme/web')).toBeInTheDocument()
  })

  it('collapses commits after ten', async () => {
    const user = userEvent.setup()
    serve(handlers(pageIssue(1, { development: Array.from({ length: 12 }, (_, i) => commit(i + 1)) })))
    const block = await development()
    expect(within(block).getAllByRole('listitem')).toHaveLength(10)
    await user.click(within(block).getByRole('button', { name: 'Show all 12' }))
    expect(within(block).getAllByRole('listitem')).toHaveLength(12)
  })

  it('links only to http and https', async () => {
    serve(handlers(pageIssue(1, { development: [item({ url: 'javascript:alert(1)' })] })))
    const block = await development()
    expect(within(block).queryByRole('link', { name: '#70 Link commits' })).not.toBeInTheDocument()
    expect(within(block).getByText('#70 Link commits')).toBeInTheDocument()
  })

  it('hides the block without links', async () => {
    serve(handlers(pageIssue(1, { development: [] })))
    renderAt('/issue/YLK-1')
    expect(await screen.findByRole('region', { name: 'Activity' })).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Development' })).not.toBeInTheDocument()
  })
})

describe('comments and git', () => {
  it('shows mentions under a comment', async () => {
    serve(handlers(pageIssue(1), {
      IssueTimeline: () => timeline([{ ...comment('c1', 'Plan'), development: [item(), commit(1, { sha: '3f2a1c0d9e' }), branch()] }]),
    }))
    renderAt('/issue/YLK-1')
    const activity = await screen.findByRole('region', { name: 'Activity' })
    const line = await within(activity).findByText(/Mentioned in/)
    expect(line).toHaveTextContent('Mentioned in #70, 3f2a1c0, ylk-1-links')
    expect(within(line).getByRole('link', { name: '#70' })).toHaveAttribute('href', 'https://forgejo.test/acme/app/pulls/70')
  })

  it('copies a link to a comment', async () => {
    const user = userEvent.setup()
    serve(handlers(pageIssue(1, { project: { id: 'p1', key: 'YLK', name: 'Yalkos', archivedAt: '2026-11-01T00:00:00Z', states: pageIssue(1).project.states } }), {
      IssueTimeline: () => timeline([comment('c1', 'Plan')]),
    }))
    renderAt('/issue/YLK-1')
    const item = (await screen.findByText('Plan')).closest('li')!
    expect(item).toHaveAttribute('id', 'comment-c1')
    await user.click(within(item).getByRole('button', { name: 'Copy link to comment' }))
    expect(await navigator.clipboard.readText()).toBe('https://yalkos.example/issue/YLK-1#comment-c1')
    expect(await screen.findByText('Copied')).toBeInTheDocument()
  })

  it('scrolls to a comment from the link, loading older activity', async () => {
    const scroll = vi.spyOn(Element.prototype, 'scrollIntoView')
    serve(handlers(pageIssue(1), {
      IssueTimeline: (vars: Vars) =>
        vars?.before ? timeline([comment('c9', 'The old one')]) : timeline([comment('c10', 'The new one')], { older: 'cur1' }),
    }))
    renderAt('/issue/YLK-1#comment-c9')
    const old = (await screen.findByText('The old one')).closest('li')!
    await waitFor(() => expect(scroll.mock.contexts).toContain(old))
    expect(old).toHaveAttribute('data-highlight', 'true')
    expect(callsOf('IssueTimeline')).toEqual([{ id: 'i1', before: null }, { id: 'i1', before: 'cur1' }])
  })
})
