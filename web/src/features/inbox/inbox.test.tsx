import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../../api/client'
import { owner, pageIssue, signedInAs } from '../../test/fixtures'
import { FakeEventSource } from '../../test/live'
import { renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

afterEach(() => {
  vi.unstubAllGlobals()
  FakeEventSource.reset()
})

type Entry = ReturnType<typeof entry>

function latest(over: Record<string, unknown> = {}) {
  return {
    id: 'n1',
    kind: 'ASSIGNED',
    actor: { id: 'u2', name: 'Anna' },
    via: 'web',
    fromState: null,
    toState: null,
    excerpt: null,
    dueDate: null,
    createdAt: new Date(Date.now() - 5 * 60_000).toISOString(),
    readAt: null as string | null,
    ...over,
  }
}

function entry(n: number, over: { latest?: Record<string, unknown>; unreadCount?: number; count?: number; title?: string } = {}) {
  return {
    issue: { id: `i${n}`, identifier: `YLK-${n}`, title: over.title ?? `Issue ${n}` },
    latest: latest({ id: `n${n}`, ...over.latest }),
    unreadCount: over.unreadCount ?? 1,
    count: over.count ?? 1,
  }
}

/** A server with a mutable inbox: marking read changes what the list and the count return. */
function inboxServer(initial: Entry[], extra: Record<string, (vars: Record<string, unknown> | undefined) => unknown> = {}) {
  let entries = initial
  const unreadTotal = () => entries.filter((e) => e.unreadCount > 0).length
  serve({
    ...signedInAs(owner),
    Inbox: (vars) => {
      const rows = vars?.unreadOnly ? entries.filter((e) => e.unreadCount > 0) : entries
      return { inbox: { nodes: rows, pageInfo: { hasNextPage: false, endCursor: null } } }
    },
    InboxUnreadCount: () => ({ inboxUnreadCount: unreadTotal() }),
    MarkInboxRead: (vars) => {
      entries = entries.map((e) => (e.issue.id === vars?.issueId ? { ...e, unreadCount: 0, latest: { ...e.latest, readAt: '2026-12-23T10:00:00Z' } } : e))
      return { markInboxRead: true }
    },
    MarkInboxUnread: (vars) => {
      entries = entries.map((e) => (e.issue.id === vars?.issueId ? { ...e, unreadCount: 1, latest: { ...e.latest, readAt: null } } : e))
      return { markInboxUnread: true }
    },
    MarkAllInboxRead: () => {
      entries = entries.map((e) => ({ ...e, unreadCount: 0, latest: { ...e.latest, readAt: '2026-12-23T10:00:00Z' } }))
      return { markAllInboxRead: true }
    },
    IssuePage: () => ({ issue: pageIssue(1) }),
    ...extra,
  })
  return { set: (next: Entry[]) => (entries = next) }
}

const rowOf = async (identifier: string) => (await screen.findByText(identifier)).closest('li') as HTMLElement

describe('inbox', () => {
  it('renders grouped items with latest line and +N more', async () => {
    inboxServer([
      entry(1, { latest: { kind: 'STATE', actor: { id: 'u3', name: 'Bob' }, via: 'mcp', fromState: 'Todo', toState: 'In Progress' }, count: 3, unreadCount: 2 }),
      entry(2, { latest: { kind: 'COMMENT', excerpt: 'Looks   good\nto me' }, count: 1 }),
      entry(3, { latest: { kind: 'DUE_SOON', actor: null, via: null, dueDate: '2026-12-24' }, count: 1 }),
      entry(4, { latest: { kind: 'OVERDUE', actor: null, via: null, dueDate: '2026-12-22' }, count: 1 }),
    ])
    renderAt('/inbox')
    const first = within(await rowOf('YLK-1'))
    expect(first.getByText('Issue 1')).toBeInTheDocument()
    expect(first.getByText('Bob via MCP changed state Todo → In Progress')).toBeInTheDocument()
    expect(first.getByText('+2 more')).toBeInTheDocument()
    expect(first.getByRole('img', { name: 'Unread' })).toBeInTheDocument()
    const second = within(await rowOf('YLK-2'))
    expect(second.getByText('Anna commented: "Looks good to me"')).toBeInTheDocument()
    expect(second.queryByText(/more$/)).not.toBeInTheDocument()
    expect(within(await rowOf('YLK-3')).getByText('Due tomorrow (2026-12-24)')).toBeInTheDocument()
    expect(within(await rowOf('YLK-4')).getByText('Overdue since 2026-12-22')).toBeInTheDocument()
  })

  it('words the other kinds like the digests', async () => {
    inboxServer([
      entry(1, { latest: { kind: 'ASSIGNED' } }),
      entry(2, { latest: { kind: 'UNASSIGNED', via: 'api' } }),
      entry(3, { latest: { kind: 'MENTIONED', via: 'cli' } }),
      entry(4, { latest: { kind: 'MENTIONED', actor: null } }),
      entry(5, { latest: { kind: 'COMMENT', excerpt: '' } }),
      entry(6, { latest: { kind: 'COMMENT', via: 'mcp', excerpt: null } }),
    ])
    renderAt('/inbox')
    expect(await screen.findByText('Anna assigned you')).toBeInTheDocument()
    expect(screen.getByText('Anna via API unassigned you')).toBeInTheDocument()
    expect(screen.getByText('Anna via CLI mentioned you')).toBeInTheDocument()
    expect(screen.getByText('Someone mentioned you')).toBeInTheDocument()
    // A comment of only an image or code has nothing to quote.
    expect(within(await rowOf('YLK-5')).getByText('Anna commented')).toBeInTheDocument()
    expect(within(await rowOf('YLK-6')).getByText('Anna via MCP commented')).toBeInTheDocument()
  })

  it('shows the age and the exact time', async () => {
    inboxServer([entry(1)])
    renderAt('/inbox')
    const time = await within(await rowOf('YLK-1')).findByText('5 min ago')
    expect(time).toHaveAttribute('title', expect.stringMatching(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/))
  })

  it('click marks read and opens the issue', async () => {
    inboxServer([entry(1)])
    renderAt('/inbox')
    await userEvent.click(await screen.findByRole('link', { name: /YLK-1/ }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/issue\/YLK-1$/))
    expect(callsOf('MarkInboxRead')).toEqual([{ issueId: 'i1' }])
  })

  it('does not mark read what is read already', async () => {
    inboxServer([entry(1, { unreadCount: 0, latest: { readAt: '2026-12-23T09:00:00Z' } })])
    renderAt('/inbox')
    await userEvent.click(await screen.findByRole('button', { name: 'All' }))
    await userEvent.click(await screen.findByRole('link', { name: /YLK-1/ }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/issue\/YLK-1$/))
    expect(callsOf('MarkInboxRead')).toEqual([])
  })

  it('mark all read clears the badge', async () => {
    inboxServer([entry(1), entry(2)])
    renderAt('/inbox')
    expect(await screen.findByRole('link', { name: 'Inbox, 2 unread' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Mark all read' }))
    expect(await screen.findByText("You're all caught up")).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Inbox' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /unread/ })).not.toBeInTheDocument()
    expect(callsOf('MarkAllInboxRead')).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Mark all read' })).toBeDisabled()
  })

  it('unread toggle', async () => {
    inboxServer([entry(1), entry(2, { unreadCount: 0, latest: { readAt: '2026-12-23T09:00:00Z' } })])
    renderAt('/inbox')
    await screen.findByText('YLK-1')
    expect(callsOf('Inbox')[0]).toMatchObject({ unreadOnly: true })
    expect(screen.queryByText('YLK-2')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Unread' })).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(screen.getByRole('button', { name: 'All' }))
    expect(await screen.findByText('YLK-2')).toBeInTheDocument()
    expect(screen.getByText('YLK-1')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'All' })).toHaveAttribute('aria-pressed', 'true')
    expect(callsOf('Inbox').at(-1)).toMatchObject({ unreadOnly: false })
  })

  it('empty state', async () => {
    inboxServer([])
    renderAt('/inbox')
    expect(await screen.findByText("You're all caught up")).toBeInTheDocument()
  })

  it('row menu marks unread and unfollows', async () => {
    inboxServer([entry(1, { unreadCount: 0, latest: { readAt: '2026-12-23T09:00:00Z' } })], {
      UnsubscribeFromIssue: () => ({ unsubscribeFromIssue: { id: 'i1', viewerSubscribed: false } }),
    })
    renderAt('/inbox')
    await userEvent.click(await screen.findByRole('button', { name: 'All' }))
    const row = await rowOf('YLK-1')
    await userEvent.click(within(row).getByRole('button', { name: 'Actions for YLK-1' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Mark unread' }))
    expect(callsOf('MarkInboxUnread')).toEqual([{ issueId: 'i1' }])
    expect(await screen.findByRole('link', { name: 'Inbox, 1 unread' })).toBeInTheDocument()

    await userEvent.click(within(await rowOf('YLK-1')).getByRole('button', { name: 'Actions for YLK-1' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Unfollow issue' }))
    expect(callsOf('UnsubscribeFromIssue')).toEqual([{ issueId: 'i1' }])
    expect(await screen.findByText('You no longer follow YLK-1')).toBeInTheDocument()
  })

  it('loads more with the end cursor', async () => {
    const pages = [
      { nodes: [entry(1)], pageInfo: { hasNextPage: true, endCursor: 'c1' } },
      { nodes: [entry(2)], pageInfo: { hasNextPage: false, endCursor: null } },
    ]
    serve({
      ...signedInAs(owner),
      Inbox: (vars) => ({ inbox: vars?.after === 'c1' ? pages[1] : pages[0] }),
      InboxUnreadCount: () => ({ inboxUnreadCount: 2 }),
    })
    renderAt('/inbox')
    await screen.findByText('YLK-1')
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }))
    expect(await screen.findByText('YLK-2')).toBeInTheDocument()
    expect(screen.getByText('YLK-1')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument()
  })

  it('shows a failed load', async () => {
    serve({
      ...signedInAs(owner),
      Inbox: () => {
        throw new GraphQLRequestError('NETWORK_ERROR', 'offline')
      },
    })
    renderAt('/inbox')
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load')
  })
})

describe('inbox badge', () => {
  it('is hidden at zero and shows the count', async () => {
    inboxServer([])
    renderAt('/my-issues')
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    const link = await within(nav).findByRole('link', { name: 'Inbox' })
    expect(link).toHaveAttribute('href', '/inbox')
    expect(link).toHaveTextContent(/^Inbox$/)
    // The link sits above My issues.
    const names = within(nav).getAllByRole('link').map((l) => l.textContent)
    expect(names.indexOf('Inbox')).toBeLessThan(names.indexOf('My issues'))
  })

  it('shows the unread count with a label for screen readers', async () => {
    inboxServer([entry(1), entry(2), entry(3)])
    renderAt('/my-issues')
    const link = await screen.findByRole('link', { name: 'Inbox, 3 unread' })
    expect(link).toHaveTextContent('3')
  })

  it('inbox live event refetches count', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    vi.stubGlobal('BroadcastChannel', undefined)
    const server = inboxServer([])
    renderAt('/my-issues')
    await screen.findByRole('link', { name: 'Inbox' })
    const before = callsOf('InboxUnreadCount').length
    server.set([entry(1), entry(2)])
    const es = FakeEventSource.live()[0]
    es.open()
    // An inbox event carries no id of its own.
    es.emit('message', { kind: 'inbox', action: 'create', userId: owner.id, via: 'web', at: '2026-12-23T10:00:00Z' }, 'e:1')
    expect(await screen.findByRole('link', { name: 'Inbox, 2 unread' })).toBeInTheDocument()
    expect(callsOf('InboxUnreadCount').length).toBeGreaterThan(before)
  })
})

describe('follow toggle', () => {
  const header = async () => within(await screen.findByRole('banner'))

  it('follow toggle calls subscribe/unsubscribe and updates', async () => {
    serve({
      ...signedInAs(owner),
      InboxUnreadCount: () => ({ inboxUnreadCount: 0 }),
      IssuePage: () => ({ issue: pageIssue(1, { viewerSubscribed: subscribed }) }),
      SubscribeToIssue: () => {
        subscribed = true
        return { subscribeToIssue: { id: 'i1', viewerSubscribed: true } }
      },
      UnsubscribeFromIssue: () => {
        subscribed = false
        return { unsubscribeFromIssue: { id: 'i1', viewerSubscribed: false } }
      },
    })
    let subscribed = false
    renderAt('/issue/YLK-1')
    const h = await header()
    const button = await h.findByRole('button', { name: 'Follow', pressed: false })
    await userEvent.click(button)
    expect(callsOf('SubscribeToIssue')).toEqual([{ issueId: 'i1' }])
    await waitFor(() => expect(button).toHaveAttribute('aria-pressed', 'true'))
    expect(button).toHaveAccessibleName('Follow')
    expect(button).toHaveTextContent(/^Follow$/)
    await userEvent.click(button)
    expect(callsOf('UnsubscribeFromIssue')).toEqual([{ issueId: 'i1' }])
    await waitFor(() => expect(button).toHaveAttribute('aria-pressed', 'false'))
    expect(button).toHaveAccessibleName('Follow')
  })

  it('keeps its name and focus while the change is on its way', async () => {
    const reply = deferred<unknown>()
    serve({
      ...signedInAs(owner),
      InboxUnreadCount: () => ({ inboxUnreadCount: 0 }),
      IssuePage: () => ({ issue: pageIssue(1, { viewerSubscribed: false }) }),
      SubscribeToIssue: () => reply.promise,
    })
    renderAt('/issue/YLK-1')
    const button = await (await header()).findByRole('button', { name: 'Follow', pressed: false })
    button.focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(button).toHaveAttribute('aria-disabled', 'true'))
    expect(button).not.toBeDisabled()
    expect(button).toHaveFocus()
    // A second press while pending sends nothing.
    await userEvent.keyboard('{Enter}')
    expect(callsOf('SubscribeToIssue')).toHaveLength(1)
    reply.resolve({ subscribeToIssue: { id: 'i1', viewerSubscribed: true } })
    await waitFor(() => expect(button).toHaveAttribute('aria-pressed', 'true'))
    expect(button).not.toHaveAttribute('aria-disabled')
    expect(button).toHaveAccessibleName('Follow')
    expect(button).toHaveFocus()
  })

  it('shows a followed issue as pressed', async () => {
    serve({
      ...signedInAs(owner),
      IssuePage: () => ({ issue: pageIssue(1, { viewerSubscribed: true }) }),
    })
    renderAt('/issue/YLK-1')
    const button = await (await header()).findByRole('button', { name: 'Follow', pressed: true })
    expect(button).toHaveTextContent(/^Follow$/)
  })
})
