import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../../api/client'
import { conn, issueRow, labelsData, milestone, owner, pageIssue, project, signedInAs, timeline } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'
import { uploadFile } from '../markdown/upload'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})
vi.mock('../markdown/upload', async (orig) => {
  const actual = await orig<typeof import('../markdown/upload')>()
  return { ...actual, uploadFile: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

let created = 2
function handlers(extra = {}) {
  created = 2
  return {
    ...signedInAs(owner),
    Labels: () => labelsData(),
    Limits: () => ({ limits: { maxUploadMb: 25 } }),
    IssueGroup: (v: Record<string, unknown> | undefined) =>
      conn((v?.filter as { state?: { eq?: string } })?.state?.eq === 's-todo' ? [issueRow(1)] : []),
    CreateLabel: (v: Record<string, unknown> | undefined) => {
      const input = v?.input as { name: string; color: string }
      return { createLabel: { id: 'new-label', name: input.name, color: input.color, description: '', isGroup: false, exclusive: false, position: 9000, parent: null, children: [] } }
    },
    CreateIssue: () => {
      created++
      return { createIssue: { id: `i${created}`, identifier: `YLK-${created}`, project: { id: 'p1' } } }
    },
    Milestones: (v: Record<string, unknown> | undefined) => ({ project: { id: v?.projectId, milestones: v?.projectId === 'p1' ? milestones : [] } }),
    CreateMilestone: () => ({ createMilestone: { id: 'm-new' } }),
    ...extra,
  }
}

const milestones = [
  milestone(1, { name: 'Bank APIs', status: 'IN_PROGRESS' }),
  milestone(2, { name: 'Launch' }),
  milestone(3, { name: 'Shipped', status: 'DONE' }),
]

/** Handlers for the issue page of YLK-1 whose milestone is the given one. */
function onIssuePage(parentMilestone: { id: string; name: string } | null) {
  return handlers({
    IssuePage: () => ({ issue: pageIssue(1, { milestone: parentMilestone }) }),
    IssueTimeline: () => timeline([]),
    IssueAttachments: () => ({ issue: { id: 'i1', attachments: [] } }),
    IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [] } } }),
    IssueMilestone: () => ({ issue: { id: 'i1', milestone: parentMilestone } }),
  })
}

async function openSubIssue() {
  renderAt('/issue/YLK-1')
  const section = await screen.findByRole('region', { name: 'Sub-issues' })
  await userEvent.click(within(section).getByRole('button', { name: 'Add sub-issue' }))
  return screen.findByRole('dialog', { name: 'New issue' })
}

async function submitTitled(dialog: HTMLElement, title: string) {
  await userEvent.type(within(dialog).getByLabelText('Title'), title)
  await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
  await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
  return callsOf('CreateIssue')[0].input as Record<string, unknown>
}

const openDialogs = () => document.querySelectorAll('dialog[open]').length
const pressC = () => fireEvent.keyDown(document.body, { key: 'c', code: 'KeyC' })

async function openCreate() {
  renderAt('/p/YLK')
  await screen.findByText('Issue 1')
  pressC()
  return screen.findByRole('dialog', { name: 'New issue' })
}

/** Opens the Labels picker and picks the named options; the picker stays open. */
async function pickLabels(dialog: HTMLElement, ...names: string[]) {
  await userEvent.click(await within(dialog).findByRole('button', { name: 'Labels' }))
  for (const name of names) await userEvent.click(await screen.findByRole('option', { name: new RegExp(name) }))
  await userEvent.keyboard('{Escape}')
}

const chipNames = (dialog: HTMLElement) => within(dialog).queryAllByTestId('label-chip').map((c) => c.textContent)

describe('create issue dialog', () => {
  it('opens with C and creates in the current project', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Fix login')
    fireEvent.keyDown(within(dialog).getByLabelText('Title'), { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input).toMatchObject({ projectId: 'p1', title: 'Fix login' })
    expect(await screen.findByText('YLK-3 created')).toBeInTheDocument()
    await waitFor(() => expect(openDialogs()).toBe(0))
  })

  it('typing c in the create dialog does not reopen it', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const title = await screen.findByLabelText('Title')
    await userEvent.type(title, 'abc')
    expect(title).toHaveValue('abc')
    expect(openDialogs()).toBe(1)
  })

  it('prefills the parent and state from the page', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    await userEvent.click(screen.getByRole('button', { name: 'Create issue in Todo' }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    expect(within(dialog).getByRole('button', { name: 'State' })).toHaveTextContent('Todo')
    await userEvent.type(within(dialog).getByLabelText('Title'), 'In todo')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')[0]?.input).toMatchObject({ stateId: 's-todo' }))
  })

  it('create more keeps properties and clears the title', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Priority' }))
    await userEvent.click(screen.getByRole('option', { name: 'High' }))
    await pickLabels(dialog, 'Performance')
    await userEvent.click(within(dialog).getByLabelText('Create more'))
    await userEvent.type(within(dialog).getByLabelText('Title'), 'First')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    await waitFor(() => expect(within(dialog).getByLabelText('Title')).toHaveValue(''))
    expect(within(dialog).getByLabelText('Title')).toHaveFocus()
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Second')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(2))
    expect(callsOf('CreateIssue')[1].input).toMatchObject({ title: 'Second', priority: 2, projectId: 'p1', labelIds: ['task', 'perf'] })
    expect(chipNames(dialog)).toEqual(['Performance'])
    expect(openDialogs()).toBe(1)
  })

  it('creates with chosen labels and the type', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await pickLabels(dialog, 'Performance', 'Security')
    expect(chipNames(dialog)).toEqual(['Performance', 'Security'])
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Labelled')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input).toMatchObject({ labelIds: ['task', 'perf', 'security'] })
  })

  it('an exclusive group keeps one label', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await pickLabels(dialog, 'Frontend')
    await pickLabels(dialog, 'Backend')
    expect(chipNames(dialog)).toEqual(['Backend'])
    await userEvent.type(within(dialog).getByLabelText('Title'), 'One area')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect((callsOf('CreateIssue')[0].input as Record<string, unknown>).labelIds).toEqual(['task', 'backend'])
  })

  it('creates a label from the picker and adds it', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Labels' }))
    await userEvent.type(await screen.findByRole('combobox'), 'newone')
    await userEvent.click(await screen.findByRole('option', { name: 'Create label "newone"' }))
    await waitFor(() => expect(callsOf('CreateLabel')).toHaveLength(1))
    expect(callsOf('CreateLabel')[0].input).toMatchObject({ name: 'newone' })
    await waitFor(() => expect(chipNames(dialog)).toEqual(['newone']))
    await userEvent.keyboard('{Escape}')
    await userEvent.type(within(dialog).getByLabelText('Title'), 'With new label')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect((callsOf('CreateIssue')[0].input as Record<string, unknown>).labelIds).toEqual(['task', 'new-label'])
  })

  it('shows an error and adds no chip when creating a label fails', async () => {
    serve(
      handlers({
        CreateLabel: () => {
          throw new GraphQLRequestError('INVALID_INPUT', 'label name is taken', { field: 'name', reason: 'taken' })
        },
      }),
    )
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Labels' }))
    await userEvent.type(await screen.findByRole('combobox'), 'newone')
    await userEvent.click(await screen.findByRole('option', { name: 'Create label "newone"' }))
    await waitFor(() => expect(callsOf('CreateLabel')).toHaveLength(1))
    expect(await screen.findByText('Already taken')).toBeInTheDocument()
    expect(chipNames(dialog)).toEqual([])
    await userEvent.keyboard('{Escape}')
    await userEvent.type(within(dialog).getByLabelText('Title'), 'No label')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect((callsOf('CreateIssue')[0].input as Record<string, unknown>).labelIds).toEqual(['task'])
  })

  it('waits for a label being created before creating the issue', async () => {
    const later = deferred<unknown>()
    serve(handlers({ CreateLabel: () => later.promise }))
    const dialog = await openCreate()
    await userEvent.type(within(dialog).getByLabelText('Title'), 'With new label')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Labels' }))
    await userEvent.type(await screen.findByRole('combobox'), 'newone')
    await userEvent.click(await screen.findByRole('option', { name: 'Create label "newone"' }))
    await waitFor(() => expect(callsOf('CreateLabel')).toHaveLength(1))
    await userEvent.keyboard('{Escape}')
    const submit = within(dialog).getByRole('button', { name: 'Create issue' })
    expect(submit).toBeDisabled()
    fireEvent.click(submit)
    fireEvent.keyDown(within(dialog).getByLabelText('Title'), { key: 'Enter', ctrlKey: true })
    await new Promise((r) => setTimeout(r, 20))
    expect(callsOf('CreateIssue')).toHaveLength(0)
    later.resolve({ createLabel: { id: 'new-label', name: 'newone', color: '#888888', description: '', isGroup: false, exclusive: false, position: 9000, parent: null, children: [] } })
    await waitFor(() => expect(chipNames(dialog)).toEqual(['newone']))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect((callsOf('CreateIssue')[0].input as Record<string, unknown>).labelIds).toEqual(['task', 'new-label'])
  })

  it('locks the properties while the issue is being saved', async () => {
    const later = deferred<unknown>()
    serve(handlers({ CreateIssue: () => later.promise }))
    const dialog = await openCreate()
    await pickLabels(dialog, 'Performance')
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Saving')
    // A picker left open when saving starts is closed.
    await userEvent.click(within(dialog).getByRole('button', { name: 'Labels' }))
    await screen.findByRole('combobox')
    fireEvent.keyDown(within(dialog).getByLabelText('Title'), { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    await waitFor(() => expect(screen.queryByRole('combobox')).not.toBeInTheDocument())
    for (const name of ['State', 'Type', 'Labels', 'Milestone', 'Priority', 'Assignee', 'Parent', 'Remove label Performance']) {
      expect(within(dialog).getByRole('button', { name })).toBeDisabled()
    }
    expect(within(dialog).getByLabelText('Due date')).toBeDisabled()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Labels' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
    expect(callsOf('CreateLabel')).toHaveLength(0)
    expect(callsOf('CreateMilestone')).toHaveLength(0)
    later.resolve({ createIssue: { id: 'i3', identifier: 'YLK-3', project: { id: 'p1' } } })
    expect(await screen.findByText('YLK-3 created')).toBeInTheDocument()
    await waitFor(() => expect(openDialogs()).toBe(0))
  })

  it('removes a chosen label with its chip button', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await pickLabels(dialog, 'Performance', 'Security')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Remove label Performance' }))
    expect(chipNames(dialog)).toEqual(['Security'])
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Fewer')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect((callsOf('CreateIssue')[0].input as Record<string, unknown>).labelIds).toEqual(['task', 'security'])
  })

  it('chooses a milestone', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    expect(await screen.findByRole('option', { name: 'Launch' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: 'Shipped' })).toBeNull()
    await userEvent.click(screen.getByRole('option', { name: 'Bank APIs' }))
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Bank APIs')
    expect(await submitTitled(dialog, 'Planned')).toMatchObject({ milestoneId: 'm1' })
  })

  it('omits the milestone when it is not touched', async () => {
    serve(handlers())
    const dialog = await openCreate()
    expect(await submitTitled(dialog, 'Plain')).not.toHaveProperty('milestoneId')
  })

  it('prefills the milestone from the milestone page', async () => {
    serve(handlers({ MilestonePage: () => ({ milestone: { ...milestones[0], description: '', createdBy: { id: owner.id }, development: [] } }) }))
    renderAt('/p/YLK/milestones/m1')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Bank APIs'))
    expect(await submitTitled(dialog, 'In milestone')).toMatchObject({ milestoneId: 'm1' })
  })

  it('prefills the parent milestone for a sub-issue', async () => {
    serve(onIssuePage({ id: 'm1', name: 'Bank APIs' }))
    const dialog = await openSubIssue()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Bank APIs'))
    expect(await submitTitled(dialog, 'Child')).toMatchObject({ parentId: 'i1', milestoneId: 'm1' })
  })

  it('omits the parent milestone while it is loading or refreshing', async () => {
    const parentMilestone = { id: 'm1', name: 'Bank APIs' }
    const later = deferred<unknown>()
    let calls = 0
    serve({
      ...onIssuePage(parentMilestone),
      IssueMilestone: () => (++calls === 1 ? { issue: { id: 'i1', milestone: parentMilestone } } : later.promise),
    })
    let dialog = await openSubIssue()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Bank APIs'))
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(openDialogs()).toBe(0))
    await userEvent.click(within(screen.getByRole('region', { name: 'Sub-issues' })).getByRole('button', { name: 'Add sub-issue' }))
    dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await waitFor(() => expect(calls).toBe(2))
    // The server gives the sub-issue its parent's milestone, so the button does not claim "No milestone".
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent(/^Milestone$/)
    const input = await submitTitled(dialog, 'Child')
    expect(input).toMatchObject({ parentId: 'i1' })
    expect(input).not.toHaveProperty('milestoneId')
    later.resolve({ issue: { id: 'i1', milestone: parentMilestone } })
  })

  it('shows a neutral milestone label when the parent milestone cannot be loaded', async () => {
    serve({
      ...onIssuePage({ id: 'm1', name: 'Bank APIs' }),
      IssueMilestone: () => {
        throw new Error('boom')
      },
    })
    const dialog = await openSubIssue()
    await waitFor(() => expect(callsOf('IssueMilestone').length).toBeGreaterThan(0))
    await new Promise((r) => setTimeout(r, 50))
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent(/^Milestone$/)
    expect(await submitTitled(dialog, 'Child')).not.toHaveProperty('milestoneId')
  })

  it('omits a cached parent milestone when refreshing it fails', async () => {
    const parentMilestone = { id: 'm1', name: 'Bank APIs' }
    let calls = 0
    serve({
      ...onIssuePage(parentMilestone),
      IssueMilestone: () => {
        if (++calls === 1) return { issue: { id: 'i1', milestone: parentMilestone } }
        throw new Error('boom')
      },
    })
    let dialog = await openSubIssue()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Bank APIs'))
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(openDialogs()).toBe(0))
    await userEvent.click(within(screen.getByRole('region', { name: 'Sub-issues' })).getByRole('button', { name: 'Add sub-issue' }))
    dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await waitFor(() => expect(calls).toBe(2))
    await new Promise((r) => setTimeout(r, 50))
    // The cached value may be stale: the server gives the sub-issue its parent's current milestone.
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent(/^Milestone$/)
    const input = await submitTitled(dialog, 'Child')
    expect(input).toMatchObject({ parentId: 'i1' })
    expect(input).not.toHaveProperty('milestoneId')
  })

  it('offers no create item until the milestone list has loaded', async () => {
    const later = deferred<unknown>()
    serve(handlers({ Milestones: () => later.promise }))
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await userEvent.type(await screen.findByRole('combobox'), 'Launch')
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
    later.resolve({ project: { id: 'p1', milestones } })
    await screen.findByRole('option', { name: 'Launch' })
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
    await userEvent.clear(screen.getByRole('combobox'))
    await userEvent.type(screen.getByRole('combobox'), 'Q1')
    expect(await screen.findByRole('option', { name: 'Create milestone "Q1"' })).toBeInTheDocument()
  })

  it('offers no create for the name of a finished milestone', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await screen.findByRole('option', { name: 'Launch' })
    await userEvent.type(screen.getByRole('combobox'), 'shipped')
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
  })

  it('No milestone on a sub-issue sends null', async () => {
    serve(onIssuePage({ id: 'm1', name: 'Bank APIs' }))
    const dialog = await openSubIssue()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Bank APIs'))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await userEvent.click(await screen.findByRole('option', { name: 'No milestone' }))
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('No milestone')
    expect(await submitTitled(dialog, 'Loose child')).toHaveProperty('milestoneId', null)
  })

  it('creating a milestone selects it', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await userEvent.type(await screen.findByRole('combobox'), 'Q1')
    await userEvent.click(await screen.findByRole('option', { name: 'Create milestone "Q1"' }))
    await waitFor(() => expect(callsOf('CreateMilestone')).toEqual([{ projectId: 'p1', input: { name: 'Q1' } }]))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Q1'))
    expect(await submitTitled(dialog, 'In Q1')).toMatchObject({ milestoneId: 'm-new' })
  })

  it('waits for a milestone being created before creating the issue', async () => {
    const later = deferred<unknown>()
    serve(handlers({ CreateMilestone: () => later.promise }))
    const dialog = await openCreate()
    await userEvent.type(within(dialog).getByLabelText('Title'), 'In Q1')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await userEvent.type(await screen.findByRole('combobox'), 'Q1')
    await userEvent.click(await screen.findByRole('option', { name: 'Create milestone "Q1"' }))
    await waitFor(() => expect(callsOf('CreateMilestone')).toHaveLength(1))
    const submit = within(dialog).getByRole('button', { name: 'Create issue' })
    expect(submit).toBeDisabled()
    fireEvent.click(submit)
    fireEvent.keyDown(within(dialog).getByLabelText('Title'), { key: 'Enter', metaKey: true })
    await new Promise((r) => setTimeout(r, 20))
    expect(callsOf('CreateIssue')).toHaveLength(0)
    later.resolve({ createMilestone: { id: 'm-new' } })
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Q1'))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input).toMatchObject({ milestoneId: 'm-new' })
  })

  it('keeps a milestone picked while another one was being created', async () => {
    const later = deferred<unknown>()
    serve(handlers({ CreateMilestone: () => later.promise }))
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await userEvent.type(await screen.findByRole('combobox'), 'Q1')
    await userEvent.click(await screen.findByRole('option', { name: 'Create milestone "Q1"' }))
    await waitFor(() => expect(callsOf('CreateMilestone')).toHaveLength(1))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await userEvent.click(await screen.findByRole('option', { name: 'Launch' }))
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Launch')
    later.resolve({ createMilestone: { id: 'm-new' } })
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Create issue' })).toBeEnabled())
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('Launch')
    expect(await submitTitled(dialog, 'Launch work')).toMatchObject({ milestoneId: 'm2' })
  })

  it('shows an error when creating a milestone fails', async () => {
    serve(
      handlers({
        CreateMilestone: () => {
          throw new GraphQLRequestError('INVALID_INPUT', 'milestone name is taken', { field: 'name', reason: 'taken' })
        },
      }),
    )
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Milestone' }))
    await userEvent.type(await screen.findByRole('combobox'), 'Q1')
    await userEvent.click(await screen.findByRole('option', { name: 'Create milestone "Q1"' }))
    expect(await screen.findByText('Already taken')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('No milestone')
    expect(await submitTitled(dialog, 'No Q1')).not.toHaveProperty('milestoneId')
  })

  it('hides creating a milestone in an archived project', async () => {
    localStorage.setItem('yalkos.lastProject', 'p1')
    serve(handlers({ ...signedInAs(owner, [project({ archivedAt: '2026-10-30T10:00:00Z' })]) }))
    renderAt('/my-issues')
    await userEvent.click(await screen.findByRole('button', { name: /New issue/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Milestone' }))
    await userEvent.type(await screen.findByRole('combobox'), 'Q1')
    expect(screen.queryByRole('option', { name: /Create milestone/ })).toBeNull()
  })

  it('changing the project clears the milestone', async () => {
    localStorage.setItem('yalkos.lastProject', 'p1')
    serve(handlers({ ...signedInAs(owner, [project(), project({ id: 'p2', key: 'WEB', name: 'Website' })]) }))
    renderAt('/my-issues')
    await userEvent.click(await screen.findByRole('button', { name: /New issue/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Milestone' }))
    await userEvent.click(await screen.findByRole('option', { name: 'Bank APIs' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Project' }))
    await userEvent.click(await screen.findByRole('option', { name: /WEB/ }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Project' })).toHaveTextContent('WEB'))
    expect(within(dialog).getByRole('button', { name: 'Milestone' })).toHaveTextContent('No milestone')
    const input = await submitTitled(dialog, 'Elsewhere')
    expect(input).toMatchObject({ projectId: 'p2' })
    expect(input).not.toHaveProperty('milestoneId')
  })

  it('clears an assignee who cannot see the private project chosen afterwards', async () => {
    localStorage.setItem('yalkos.lastProject', 'p1')
    // SEC is private and Andrii (u2) is not in it.
    const sec = project({ id: 'p2', key: 'SEC', name: 'Secret', visibility: 'PRIVATE', members: [{ id: owner.id, name: owner.name }] })
    serve(handlers({ ...signedInAs(owner, [project(), sec]) }))
    renderAt('/my-issues')
    await userEvent.click(await screen.findByRole('button', { name: /New issue/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Assignee' }))
    await userEvent.click(await screen.findByRole('option', { name: 'Andrii' }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Assignee' })).toHaveTextContent('Andrii'))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Project' }))
    await userEvent.click(await screen.findByRole('option', { name: /SEC/ }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Assignee' })).not.toHaveTextContent('Andrii'))
    const input = await submitTitled(dialog, 'Quiet')
    expect(input).toMatchObject({ projectId: 'p2' })
    expect(input).not.toHaveProperty('assigneeId')
  })

  it('control: keeps an assignee who can see the newly chosen project', async () => {
    localStorage.setItem('yalkos.lastProject', 'p1')
    const sec = project({ id: 'p2', key: 'SEC', name: 'Secret', visibility: 'PRIVATE' })
    serve(handlers({ ...signedInAs(owner, [project(), sec]) }))
    renderAt('/my-issues')
    await userEvent.click(await screen.findByRole('button', { name: /New issue/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Assignee' }))
    await userEvent.click(await screen.findByRole('option', { name: 'Andrii' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Project' }))
    await userEvent.click(await screen.findByRole('option', { name: /SEC/ }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Project' })).toHaveTextContent('SEC'))
    const input = await submitTitled(dialog, 'Shared')
    expect(input).toMatchObject({ projectId: 'p2', assigneeId: 'u2' })
  })

  it('shows a server field error under the field', async () => {
    serve(
      handlers({
        CreateIssue: () => {
          throw new GraphQLRequestError('INVALID_INPUT', 'title must be at most 255 characters', { field: 'title', reason: 'too_long', params: { max: 255 } })
        },
      }),
    )
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    const title = within(dialog).getByLabelText('Title')
    await userEvent.type(title, 'x')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    const err = await within(dialog).findByText('Must be at most 255 characters')
    expect(title).toHaveAttribute('aria-describedby', err.id)
    expect(title).toHaveAttribute('aria-invalid', 'true')
  })

  it('opens from the sidebar with the last used project on My issues', async () => {
    localStorage.setItem('yalkos.lastProject', 'p1')
    serve(handlers())
    renderAt('/my-issues')
    await userEvent.click(await screen.findByRole('button', { name: /New issue/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    expect(await within(dialog).findByRole('button', { name: 'Project' })).toHaveTextContent('YLK')
  })

  it('sends uploads pasted into the description as attachmentIds', async () => {
    vi.mocked(uploadFile).mockResolvedValue({ id: 'a1', url: '/api/attachments/a1/shot.png', name: 'shot.png', size: 3, contentType: 'image/png', inline: true })
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.type(within(dialog).getByLabelText('Title'), 'With screenshot')
    const desc = within(dialog).getByRole('textbox', { name: 'Description' })
    fireEvent.paste(desc, { clipboardData: { files: [new File(['abc'], 'shot.png', { type: 'image/png' })], types: ['Files'], getData: () => '' } })
    await waitFor(() => expect(desc).toHaveValue('![shot.png](/api/attachments/a1/shot.png)'))
    expect(vi.mocked(uploadFile)).toHaveBeenCalledWith(expect.any(File), undefined)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input).toMatchObject({ description: '![shot.png](/api/attachments/a1/shot.png)', attachmentIds: ['a1'] })
  })

  it('waits for uploads before creating', async () => {
    let finish!: (r: Awaited<ReturnType<typeof uploadFile>>) => void
    vi.mocked(uploadFile).mockReturnValue(new Promise((r) => { finish = r }))
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Busy')
    const desc = within(dialog).getByRole('textbox', { name: 'Description' })
    fireEvent.paste(desc, { clipboardData: { files: [new File(['x'], 'a.png', { type: 'image/png' })], types: ['Files'], getData: () => '' } })
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Create issue' })).toBeDisabled())
    fireEvent.keyDown(desc, { key: 'Enter', ctrlKey: true })
    expect(callsOf('CreateIssue')).toHaveLength(0)
    finish({ id: 'a1', url: '/api/attachments/a1/a.png', name: 'a.png', size: 1, contentType: 'image/png', inline: true })
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Create issue' })).toBeEnabled())
  })
})
