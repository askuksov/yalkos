import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { conn, member, owner, project, signedInAs } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

type Vars = Record<string, unknown> | undefined

const impact = (usersLosingAccess: number, issuesUnassigned: number, milestonesLeadCleared = 0) => () => ({
  project: { id: 'p1', accessImpact: { usersLosingAccess, issuesUnassigned, milestonesLeadCleared } },
})

const updated = (v: Vars) => ({
  updateProject: { id: 'p1', key: 'YLK', name: 'Yalkos', description: '', icon: null, color: null, visibility: (v?.input as { visibility?: string } | undefined)?.visibility },
})

describe('project visibility', () => {
  it('admin makes a project private after seeing what it takes away', async () => {
    serve({ ...signedInAs(owner), ProjectAccessImpact: impact(3, 12), UpdateProject: updated })
    renderAt('/p/YLK/settings')
    const group = await screen.findByRole('radiogroup', { name: 'Visibility' })
    expect(within(group).getByRole('radio', { name: 'Workspace' })).toBeChecked()
    expect(within(group).getByText('Everyone in the workspace can see and join')).toBeInTheDocument()
    await userEvent.click(within(group).getByRole('radio', { name: 'Private' }))
    const dialog = await screen.findByRole('dialog', { name: 'Make project private' })
    expect(
      await within(dialog).findByText("3 workspace members who aren't in this project will lose access · 12 issues will be unassigned."),
    ).toBeInTheDocument()
    expect(callsOf('ProjectAccessImpact')).toEqual([{ id: 'p1', visibility: 'PRIVATE' }])
    await userEvent.click(within(dialog).getByRole('button', { name: 'Make private' }))
    await waitFor(() => expect(callsOf('UpdateProject')).toEqual([{ id: 'p1', input: { visibility: 'PRIVATE' } }]))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('uses singular forms for one user and one issue', async () => {
    serve({ ...signedInAs(owner), ProjectAccessImpact: impact(1, 1) })
    renderAt('/p/YLK/settings')
    await userEvent.click(await screen.findByRole('radio', { name: 'Private' }))
    const dialog = await screen.findByRole('dialog', { name: 'Make project private' })
    expect(
      await within(dialog).findByText("1 workspace member who isn't in this project will lose access · 1 issue will be unassigned."),
    ).toBeInTheDocument()
  })

  it('says how many milestones lose their lead', async () => {
    serve({ ...signedInAs(owner), ProjectAccessImpact: impact(3, 12, 2) })
    renderAt('/p/YLK/settings')
    await userEvent.click(await screen.findByRole('radio', { name: 'Private' }))
    const dialog = await screen.findByRole('dialog', { name: 'Make project private' })
    expect(
      await within(dialog).findByText("3 workspace members who aren't in this project will lose access · 12 issues will be unassigned."),
    ).toBeInTheDocument()
    // A sentence of its own, so a translation keeps its own word order.
    expect(within(dialog).getByText('2 milestones will lose their lead.')).toBeInTheDocument()
  })

  it('uses the singular for one milestone', async () => {
    serve({ ...signedInAs(owner), ProjectAccessImpact: impact(1, 0, 1) })
    renderAt('/p/YLK/settings')
    await userEvent.click(await screen.findByRole('radio', { name: 'Private' }))
    const dialog = await screen.findByRole('dialog', { name: 'Make project private' })
    expect(
      await within(dialog).findByText("1 workspace member who isn't in this project will lose access · 0 issues will be unassigned."),
    ).toBeInTheDocument()
    expect(within(dialog).getByText('1 milestone will lose its lead.')).toBeInTheDocument()
  })

  it('asks for fresh counts on every opening, also while an earlier request still runs', async () => {
    const answers = [deferred<unknown>(), deferred<unknown>()]
    serve({ ...signedInAs(owner), ProjectAccessImpact: () => answers[callsOf('ProjectAccessImpact').length - 1].promise })
    renderAt('/p/YLK/settings')
    await userEvent.click(await screen.findByRole('radio', { name: 'Private' }))
    await userEvent.click(within(await screen.findByRole('dialog', { name: 'Make project private' })).getByRole('button', { name: 'Cancel' }))
    await userEvent.click(screen.getByRole('radio', { name: 'Private' }))
    const dialog = await screen.findByRole('dialog', { name: 'Make project private' })
    await waitFor(() => expect(callsOf('ProjectAccessImpact')).toHaveLength(2))
    expect(within(dialog).getByRole('button', { name: 'Make private' })).toBeDisabled()
    answers[0].resolve(impact(3, 12)())
    answers[1].resolve(impact(1, 1)())
    expect(
      await within(dialog).findByText("1 workspace member who isn't in this project will lose access · 1 issue will be unassigned."),
    ).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Make private' })).toBeEnabled()
  })

  it('cancel keeps the visibility', async () => {
    serve({ ...signedInAs(owner), ProjectAccessImpact: impact(0, 0) })
    renderAt('/p/YLK/settings')
    await userEvent.click(await screen.findByRole('radio', { name: 'Private' }))
    const dialog = await screen.findByRole('dialog', { name: 'Make project private' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(screen.getByRole('radio', { name: 'Workspace' })).toBeChecked()
    expect(callsOf('UpdateProject')).toEqual([])
  })

  it('admin makes a private project visible again', async () => {
    serve({ ...signedInAs(owner, [project({ visibility: 'PRIVATE' })]), UpdateProject: updated })
    renderAt('/p/YLK/settings')
    expect(await screen.findByRole('radio', { name: 'Private' })).toBeChecked()
    await userEvent.click(screen.getByRole('radio', { name: 'Workspace' }))
    const dialog = await screen.findByRole('dialog', { name: 'Make project visible' })
    expect(within(dialog).getByText('Everyone in the workspace will see this project and its issues.')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Make visible' }))
    await waitFor(() => expect(callsOf('UpdateProject')).toEqual([{ id: 'p1', input: { visibility: 'WORKSPACE' } }]))
    expect(callsOf('ProjectAccessImpact')).toEqual([])
  })

  it('member sees the value read-only', async () => {
    serve(signedInAs(member, [project({ visibility: 'PRIVATE' })]))
    renderAt('/p/YLK/settings')
    expect(await screen.findByText('Only project members, Owners and Admins')).toBeInTheDocument()
    expect(screen.getByText('Private')).toBeInTheDocument()
    expect(screen.queryByRole('radio', { name: 'Private' })).not.toBeInTheDocument()
    expect(screen.queryByRole('radio', { name: 'Workspace' })).not.toBeInTheDocument()
  })

  it('admin creates a private project', async () => {
    serve({
      ...signedInAs(owner),
      BrowseProjects: () => ({ projects: { nodes: [] } }),
      IssueGroup: () => conn([]),
      CreateProject: (v: Vars) => ({ createProject: { id: 'p9', key: (v?.input as { key?: string } | undefined)?.key } }),
    })
    renderAt('/projects')
    await userEvent.click(await screen.findByRole('button', { name: 'Create project' }))
    const dialog = await screen.findByRole('dialog', { name: 'Create project' })
    await userEvent.type(within(dialog).getByLabelText('Name'), 'Secret')
    const group = within(dialog).getByRole('radiogroup', { name: 'Visibility' })
    expect(within(group).getByRole('radio', { name: 'Workspace' })).toBeChecked()
    await userEvent.click(within(group).getByRole('radio', { name: 'Private' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create project' }))
    await waitFor(() => expect(callsOf('CreateProject')).toEqual([{ input: { name: 'Secret', key: 'SEC', visibility: 'PRIVATE' } }]))
  })
})
