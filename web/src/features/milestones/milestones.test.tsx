import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../../api/client'
import { conn, issueRow, labelsData, member, milestone, owner, pageIssue, project, signedInAs, timeline } from '../../test/fixtures'
import { refetchAndSettle, renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'
import { ToastProvider } from '../../ui/Toast'
import { MilestonePicker } from './MilestonePicker'
import { useMilestoneReorder } from './useMilestoneReorder'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

type Vars = Record<string, unknown> | undefined

const bank = milestone(1, {
  name: 'Bank APIs', status: 'IN_PROGRESS', progress: { completed: 12, total: 30 }, targetDate: '2026-01-01', overdue: true,
  lead: { id: owner.id, name: owner.name },
})
const launch = milestone(2, { name: 'Launch', targetDate: '2027-05-01' })

function handlers(extra = {}) {
  return {
    ...signedInAs(owner, [project(), project({ id: 'p2', key: 'WEB', name: 'Website' })]),
    Labels: () => labelsData(),
    Limits: () => ({ limits: { maxUploadMb: 25 } }),
    Milestones: () => ({ project: { id: 'p1', milestones: [bank, launch] } }),
    MilestonePage: () => ({ milestone: { ...bank, description: 'Connect *banks*', createdBy: { id: owner.id }, development: [] } }),
    IssueGroup: (v: Vars) => conn((v?.filter as { state?: { eq?: string } } | undefined)?.state?.eq === 's-todo' ? [issueRow(1)] : []),
    IssueTimeline: () => timeline([]),
      IssueAttachments: () => ({ issue: { id: 'i1', attachments: [] } }),
    IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [] } } }),
    ...extra,
  }
}

const pressKey = (key: string) => fireEvent.keyDown(document.body, { key, code: `Key${key.toUpperCase()}` })

describe('milestones', () => {
  it('shows development on the milestone page', async () => {
    serve(handlers({
      MilestonePage: () => ({
        milestone: {
          ...bank, description: '', createdBy: { id: owner.id },
          development: [{
            id: 'g1', kind: 'PULL_REQUEST', repository: 'acme/app', repositoryUrl: 'https://forgejo.test/acme/app', title: 'Bank sync',
            branch: 'x', sha: 'abc', number: 4, state: 'OPEN', url: 'https://forgejo.test/acme/app/pulls/4', at: '2026-12-03T10:00:00Z', ci: null,
          }],
        },
      }),
    }))
    renderAt('/p/YLK/milestones/m1')
    const block = await screen.findByRole('region', { name: 'Development' })
    expect(within(block).getByRole('link', { name: '#4 Bank sync' })).toHaveAttribute('href', 'https://forgejo.test/acme/app/pulls/4')
  })

  it('keeps the milestone page when a background refetch fails', async () => {
    let fail = false
    serve(handlers({
      MilestonePage: () => {
        if (fail) throw new GraphQLRequestError('NETWORK_ERROR', 'offline')
        return { milestone: { ...bank, description: 'Connect *banks*', createdBy: { id: owner.id }, development: [] } }
      },
    }))
    const view = renderAt('/p/YLK/milestones/m1')
    await screen.findByDisplayValue('Bank APIs')
    fail = true
    await refetchAndSettle(view.client, { queryKey: ['milestone'] })
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByDisplayValue('Bank APIs')).toBeInTheDocument()
  })

  it('an untouched name follows a rename made elsewhere', async () => {
    let name = 'Bank APIs'
    serve(handlers({
      MilestonePage: () => ({ milestone: { ...bank, name, description: '', createdBy: { id: owner.id }, development: [] } }),
      UpdateMilestone: () => ({ updateMilestone: { ...bank, name, description: '' } }),
    }))
    const view = renderAt('/p/YLK/milestones/m1')
    const input = await screen.findByRole('textbox', { name: 'Name' })
    expect(input).toHaveValue('Bank APIs')
    name = 'Bank integrations'
    await refetchAndSettle(view.client, { queryKey: ['milestone'] })
    expect(input).toHaveValue('Bank integrations')
    // Focus and leave without typing: nothing is sent back.
    await userEvent.click(input)
    await userEvent.tab()
    await new Promise((r) => setTimeout(r, 20))
    expect(callsOf('UpdateMilestone')).toEqual([])
  })

  it('a typed name survives a rename made elsewhere', async () => {
    let name = 'Bank APIs'
    serve(handlers({
      MilestonePage: () => ({ milestone: { ...bank, name, description: '', createdBy: { id: owner.id }, development: [] } }),
    }))
    const view = renderAt('/p/YLK/milestones/m1')
    const input = await screen.findByRole('textbox', { name: 'Name' })
    await userEvent.clear(input)
    await userEvent.type(input, 'Cards')
    name = 'Bank integrations'
    await refetchAndSettle(view.client, { queryKey: ['milestone'] })
    expect(screen.getByRole('heading', { name: 'Bank integrations' })).toBeInTheDocument()
    expect(input).toHaveValue('Cards')
  })

  it('lists milestones with progress and overdue date', async () => {
    serve(handlers())
    renderAt('/p/YLK/milestones')
    const row = (await screen.findByRole('link', { name: 'Bank APIs' })).closest('li') as HTMLElement
    expect(within(row).getByText('12/30')).toBeInTheDocument()
    expect(within(row).getByText('In progress')).toBeInTheDocument()
    expect(within(row).getByText('2026-01-01')).toHaveAttribute('data-overdue', 'true')
    expect(within(row).getByRole('progressbar')).toHaveAttribute('aria-valuenow', '12')
    const date = within(row).getByText('2026-01-01')
    expect(date.compareDocumentPosition(within(row).getByRole('progressbar')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const other = screen.getByRole('link', { name: 'Launch' }).closest('li') as HTMLElement
    expect(within(other).getByText('2027-05-01')).not.toHaveAttribute('data-overdue', 'true')
    expect(within(other).getByText('Planned')).toBeInTheDocument()
  })

  it('opens the new milestone dialog when ?new=1 arrives on the mounted page', async () => {
    serve(handlers())
    const { router } = renderAt('/p/YLK/milestones')
    await screen.findByRole('link', { name: 'Bank APIs' })
    expect(screen.queryByRole('dialog', { name: 'New milestone' })).not.toBeInTheDocument()
    await act(() => router.navigate('/p/YLK/milestones?new=1'))
    expect(await screen.findByRole('dialog', { name: 'New milestone' })).toBeInTheDocument()
    await waitFor(() => expect(router.state.location.search).toBe(''))
  })

  it('opens the dialog on initial ?new=1 (control)', async () => {
    serve(handlers())
    renderAt('/p/YLK/milestones?new=1')
    expect(await screen.findByRole('dialog', { name: 'New milestone' })).toBeInTheDocument()
  })

  it('drops ?new=1 after an initial open', async () => {
    serve(handlers())
    const { router } = renderAt('/p/YLK/milestones?new=1')
    await screen.findByRole('dialog', { name: 'New milestone' })
    await waitFor(() => expect(router.state.location.search).toBe(''))
  })

  it('does not reopen the dialog after it was closed', async () => {
    serve(handlers())
    const { router } = renderAt('/p/YLK/milestones')
    await screen.findByRole('link', { name: 'Bank APIs' })
    await act(() => router.navigate('/p/YLK/milestones?new=1'))
    const dialog = await screen.findByRole('dialog', { name: 'New milestone' })
    await waitFor(() => expect(router.state.location.search).toBe(''))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'New milestone' })).not.toBeInTheDocument())
    expect(router.state.location.search).toBe('')
  })

  it('keeps other search params when dropping new', async () => {
    serve(handlers())
    const { router } = renderAt('/p/YLK/milestones')
    await screen.findByRole('link', { name: 'Bank APIs' })
    await act(() => router.navigate('/p/YLK/milestones?new=1&x=2'))
    await screen.findByRole('dialog', { name: 'New milestone' })
    await waitFor(() => expect(router.state.location.search).toBe('?x=2'))
  })

  it.each([
    ['?new=0&x=2', '?x=2'],
    ['?new=', ''],
  ])('drops a new parameter other than 1 without opening the dialog (%s)', async (search, expected) => {
    serve(handlers())
    const { router } = renderAt(`/p/YLK/milestones${search}`)
    await screen.findByRole('link', { name: 'Bank APIs' })
    await waitFor(() => expect(router.state.location.search).toBe(expected))
    expect(screen.queryByRole('dialog', { name: 'New milestone' })).not.toBeInTheDocument()
  })

  it('does not open the dialog on an archived project', async () => {
    serve({
      ...handlers(),
      ...signedInAs(owner, [project({ archivedAt: '2026-01-01T00:00:00Z' })]),
    })
    const { router } = renderAt('/p/YLK/milestones')
    await screen.findByRole('link', { name: 'Bank APIs' })
    await act(() => router.navigate('/p/YLK/milestones?new=1'))
    await waitFor(() => expect(router.state.location.search).toBe(''))
    expect(screen.queryByRole('dialog', { name: 'New milestone' })).not.toBeInTheDocument()
  })

  it('sets a manual status and returns to automatic', async () => {
    serve(handlers({ UpdateMilestone: () => ({ updateMilestone: { ...bank, description: '' } }) }))
    renderAt('/p/YLK/milestones/m1')
    const status = await screen.findByRole('combobox', { name: 'Status' })
    expect(within(status).getByRole('option', { name: 'Automatic (In progress)' })).toBeInTheDocument()
    await userEvent.selectOptions(status, 'CANCELED')
    await waitFor(() => expect(callsOf('UpdateMilestone')).toEqual([{ id: 'm1', input: { status: 'CANCELED' } }]))
    await userEvent.selectOptions(status, 'auto')
    await waitFor(() => expect(callsOf('UpdateMilestone')[1]).toEqual({ id: 'm1', input: { statusAutomatic: true } }))
  })

  it('keeps the description draft when another field saves', async () => {
    serve(handlers({ UpdateMilestone: () => ({ updateMilestone: { ...bank, description: 'Connect *banks*' } }) }))
    renderAt('/p/YLK/milestones/m1')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit description' }))
    const box = screen.getByRole('textbox', { name: 'Description' })
    await userEvent.type(box, ' and cards')
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Status' }), 'CANCELED')
    await waitFor(() => expect(callsOf('UpdateMilestone')).toHaveLength(1))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.getByRole('textbox', { name: 'Description' })).toHaveValue('Connect *banks* and cards')
  })

  describe('in a private project', () => {
    // Andrii (member fixture) is a workspace member outside the project.
    const privateHandlers = () => handlers(signedInAs(owner, [project({ visibility: 'PRIVATE', members: [{ id: owner.id, name: owner.name }] })]))
    const mentionNames = async () => {
      // The mention picker's list, next to its search field (the page has other listboxes).
      const input = await screen.findByPlaceholderText('Mention someone')
      const list = input.parentElement?.querySelector<HTMLElement>('[role="listbox"]') as HTMLElement
      await waitFor(() => expect(within(list).queryByRole('option', { name: 'Andrii' })).toBeNull())
      return within(list).getAllByRole('option').map((o) => o.querySelector('span:last-of-type')?.textContent)
    }

    it('offers for mentions in the description only users who can see the project', async () => {
      serve(privateHandlers())
      renderAt('/p/YLK/milestones/m1')
      await userEvent.click(await screen.findByRole('button', { name: 'Edit description' }))
      await userEvent.type(screen.getByRole('textbox', { name: 'Description' }), ' @')
      expect(await mentionNames()).toEqual(['Olga'])
    })

    it('does the same in a new milestone', async () => {
      serve(privateHandlers())
      renderAt('/p/YLK/milestones?new=1')
      const dialog = await screen.findByRole('dialog', { name: 'New milestone' })
      await userEvent.type(within(dialog).getByRole('textbox', { name: 'Description' }), '@')
      expect(await mentionNames()).toEqual(['Olga'])
    })

    const leadOptions = (select: HTMLElement) => within(select).getAllByRole('option').map((o) => o.textContent)

    it('offers as lead only users who can see the project', async () => {
      serve(privateHandlers())
      renderAt('/p/YLK/milestones/m1')
      const select = await screen.findByRole('combobox', { name: 'Lead' })
      await waitFor(() => expect(leadOptions(select)).toEqual(['No lead', 'Olga']))
    })

    it('keeps showing a stored lead who no longer sees the project', async () => {
      serve(handlers({
        ...signedInAs(owner, [project({ visibility: 'PRIVATE', members: [{ id: owner.id, name: owner.name }] })]),
        MilestonePage: () => ({
          milestone: { ...bank, lead: { id: member.id, name: member.name }, description: '', createdBy: { id: owner.id }, development: [] },
        }),
      }))
      renderAt('/p/YLK/milestones/m1')
      const select = await screen.findByRole('combobox', { name: 'Lead' })
      await waitFor(() => expect(leadOptions(select)).toEqual(['No lead', 'Andrii', 'Olga']))
      expect(select).toHaveValue(member.id)
    })

    it('drops the picked lead of a new milestone when that person loses access', async () => {
      let members = [{ id: owner.id, name: owner.name }, { id: member.id, name: member.name }]
      const base = signedInAs(owner, [project({ visibility: 'PRIVATE', members })])
      serve(handlers({
        ...base,
        Project: () => ({ project: project({ visibility: 'PRIVATE', members }) }),
        CreateMilestone: () => ({ createMilestone: { id: 'm-new' } }),
      }))
      const view = renderAt('/p/YLK/milestones?new=1')
      const dialog = await screen.findByRole('dialog', { name: 'New milestone' })
      const select = within(dialog).getByRole('combobox', { name: 'Lead' })
      await waitFor(() => expect(leadOptions(select)).toEqual(['No lead', 'Andrii', 'Olga']))
      await userEvent.selectOptions(select, member.id)

      members = [{ id: owner.id, name: owner.name }]
      await refetchAndSettle(view.client, { queryKey: ['project'] })
      await waitFor(() => expect(leadOptions(select)).toEqual(['No lead', 'Olga']))
      expect(select).toHaveValue('')
      await userEvent.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'Q1')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Create milestone' }))
      await waitFor(() => expect(callsOf('CreateMilestone')).toEqual([{ projectId: 'p1', input: { name: 'Q1' } }]))
    })

    it('offers as lead of a new milestone only users who can see the project', async () => {
      serve(privateHandlers())
      renderAt('/p/YLK/milestones?new=1')
      const dialog = await screen.findByRole('dialog', { name: 'New milestone' })
      const select = within(dialog).getByRole('combobox', { name: 'Lead' })
      await waitFor(() => expect(leadOptions(select)).toEqual(['No lead', 'Olga']))
    })
  })

  it('offers every workspace user as lead in a workspace project', async () => {
    serve(handlers())
    renderAt('/p/YLK/milestones/m1')
    const select = await screen.findByRole('combobox', { name: 'Lead' })
    await waitFor(() => expect(within(select).getAllByRole('option').map((o) => o.textContent)).toEqual(['No lead', 'Andrii', 'Olga']))
  })

  it('shows milestone issues as a list with a fixed filter', async () => {
    serve(handlers())
    renderAt('/p/YLK/milestones/m1')
    expect(await screen.findByText('Issue 1')).toBeInTheDocument()
    const filters = callsOf('IssueGroup').map((c) => c.filter as Record<string, unknown>)
    expect(filters.length).toBeGreaterThan(0)
    for (const f of filters) expect(f.milestone).toEqual({ eq: 'm1' })
    expect(screen.getByText('Milestone: Bank APIs')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Remove filter: Milestone' })).toBeNull()
  })

  it('M sets the milestone of the open issue', async () => {
    serve(handlers({
      IssuePage: () => ({ issue: pageIssue(1) }),
      UpdateIssue: () => ({ updateIssue: { ...issueRow(1), milestone: { id: 'm1', name: 'Bank APIs' } } }),
    }))
    renderAt('/issue/YLK-1')
    await screen.findByRole('complementary', { name: 'Properties' })
    pressKey('m')
    const palette = await screen.findByRole('dialog', { name: 'Command palette' })
    await userEvent.click(await within(palette).findByRole('option', { name: 'Bank APIs' }))
    await waitFor(() => expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { milestoneId: 'm1' } }]))
  })

  it('move confirm mentions the milestone', async () => {
    serve(handlers({ IssuePage: () => ({ issue: pageIssue(1, { milestone: { id: 'm1', name: 'Bank APIs' } }) }) }))
    renderAt('/issue/YLK-1')
    const props = await screen.findByRole('complementary', { name: 'Properties' })
    await userEvent.click(within(props).getByRole('button', { name: 'Move' }))
    const dialog = await screen.findByRole('dialog', { name: 'Move to project' })
    await userEvent.click(await within(dialog).findByRole('option', { name: /WEB/ }))
    expect(await within(dialog).findByText(/Its milestone will be removed\./)).toBeInTheDocument()
  })

  it('offers to create a milestone for unknown text', async () => {
    const onCreate = vi.fn()
    const list = [{ id: 'm1', name: 'Bank APIs' }]
    const { unmount } = render(<MilestonePicker milestones={list} value={null} onSelect={vi.fn()} onClose={vi.fn()} onCreate={onCreate} />)
    await userEvent.type(screen.getByRole('combobox'), 'Q1')
    await userEvent.click(screen.getByRole('option', { name: 'Create milestone "Q1"' }))
    expect(onCreate).toHaveBeenCalledWith('Q1')
    await userEvent.clear(screen.getByRole('combobox'))
    await userEvent.type(screen.getByRole('combobox'), 'bank apis')
    expect(screen.getByRole('option', { name: 'Bank APIs' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
    unmount()
    const taken = render(<MilestonePicker milestones={list} takenNames={['Bank APIs', 'Shipped']} value={null} onSelect={vi.fn()} onClose={vi.fn()} onCreate={onCreate} />)
    await userEvent.type(screen.getByRole('combobox'), 'shipped')
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
    taken.unmount()
    render(<MilestonePicker milestones={list} value={null} onSelect={vi.fn()} onClose={vi.fn()} />)
    await userEvent.type(screen.getByRole('combobox'), 'Q1')
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
  })

  it('creates a milestone from the issue page picker', async () => {
    serve(handlers({
      IssuePage: () => ({ issue: pageIssue(1) }),
      CreateMilestone: () => ({ createMilestone: { id: 'm-new' } }),
      UpdateIssue: () => ({ updateIssue: { ...issueRow(1), milestone: { id: 'm-new', name: 'Q1' } } }),
    }))
    renderAt('/issue/YLK-1')
    const props = await screen.findByRole('complementary', { name: 'Properties' })
    await userEvent.click(within(props).getByTitle('Milestone'))
    await userEvent.type(await screen.findByRole('combobox'), 'Q1')
    await userEvent.click(await screen.findByRole('option', { name: 'Create milestone "Q1"' }))
    await waitFor(() => expect(callsOf('CreateMilestone')).toEqual([{ projectId: 'p1', input: { name: 'Q1' } }]))
    await waitFor(() => expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { milestoneId: 'm-new' } }]))
  })

  it('keeps a milestone picked on the issue page while another one was being created', async () => {
    const later = deferred<unknown>()
    serve(handlers({
      IssuePage: () => ({ issue: pageIssue(1) }),
      CreateMilestone: () => later.promise,
      UpdateIssue: (v: Vars) => {
        const id = (v?.input as { milestoneId?: string } | undefined)?.milestoneId
        return { updateIssue: { ...issueRow(1), milestone: id === 'm2' ? { id: 'm2', name: 'Launch' } : { id, name: 'Q1' } } }
      },
    }))
    renderAt('/issue/YLK-1')
    const props = await screen.findByRole('complementary', { name: 'Properties' })
    await userEvent.click(within(props).getByTitle('Milestone'))
    await userEvent.type(await screen.findByRole('combobox'), 'Q1')
    await userEvent.click(await screen.findByRole('option', { name: 'Create milestone "Q1"' }))
    await waitFor(() => expect(callsOf('CreateMilestone')).toHaveLength(1))
    await userEvent.click(within(props).getByTitle('Milestone'))
    await userEvent.click(await screen.findByRole('option', { name: 'Launch' }))
    await waitFor(() => expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { milestoneId: 'm2' } }]))
    later.resolve({ createMilestone: { id: 'm-new' } })
    await waitFor(() => expect(callsOf('Milestones').length).toBeGreaterThan(1))
    await new Promise((r) => setTimeout(r, 20))
    expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { milestoneId: 'm2' } }])
  })

  it('offers no create item on the issue page until the milestone list has loaded', async () => {
    const later = deferred<unknown>()
    serve(handlers({ IssuePage: () => ({ issue: pageIssue(1) }), Milestones: () => later.promise }))
    renderAt('/issue/YLK-1')
    const props = await screen.findByRole('complementary', { name: 'Properties' })
    await userEvent.click(within(props).getByTitle('Milestone'))
    await userEvent.type(await screen.findByRole('combobox'), 'Launch')
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
    later.resolve({ project: { id: 'p1', milestones: [bank, launch] } })
    await screen.findByRole('option', { name: 'Launch' })
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
  })

  it('reorders milestones by drag end', async () => {
    mocked.mockResolvedValue({ reorderMilestones: [] } as never)
    const qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } })
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <ToastProvider>{children}</ToastProvider>
      </QueryClientProvider>
    )
    const { result } = renderHook(() => useMilestoneReorder('p1', 'YLK', ['a', 'b', 'c']), { wrapper })
    act(() => result.current.onDragEnd({ active: { id: 'c' }, over: { id: 'a' } } as never))
    await waitFor(() => expect(mocked.mock.calls[0]?.[1]).toEqual({ projectId: 'p1', milestoneIds: ['c', 'a', 'b'] }))
  })
})
