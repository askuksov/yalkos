import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { member, owner, project, signedInAs } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, mocked, serve } from '../../test/serve'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

const impact = (usersLosingAccess: number, issuesUnassigned: number) => () => ({
  project: { id: 'p1', accessImpact: { usersLosingAccess, issuesUnassigned } },
})

const removed = () => ({ removeProjectMember: { id: 'p1', isMember: false } })
const added = () => ({ addProjectMember: { id: 'p1', isMember: true } })

const membersList = () => screen.getByRole('list', { name: 'Members' })

describe('project members', () => {
  it('a member of a private project adds anyone, removes no one and may leave', async () => {
    serve({ ...signedInAs(member, [project({ visibility: 'PRIVATE', members: [{ id: member.id, name: member.name }] })]), AddProjectMember: added })
    renderAt('/p/YLK/settings')
    const row = await screen.findByText('Andrii (you)')
    expect(within(row.closest('li')!).getByRole('button', { name: 'Leave' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Add member' }))
    await userEvent.click(await screen.findByRole('option', { name: 'Olga' }))
    await waitFor(() => expect(callsOf('AddProjectMember')).toEqual([{ projectId: 'p1', userId: owner.id }]))
  })

  it('a member of a private project cannot remove others', async () => {
    serve(signedInAs(member, [project({ visibility: 'PRIVATE' })]))
    renderAt('/p/YLK/settings')
    await screen.findByText('Andrii (you)')
    expect(within(membersList()).queryByRole('button', { name: 'Remove Olga' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Add member' })).toBeInTheDocument()
  })

  it('a member of a workspace project only leaves', async () => {
    serve({ ...signedInAs(member), RemoveProjectMember: removed })
    renderAt('/p/YLK/settings')
    await screen.findByText('Andrii (you)')
    expect(screen.queryByRole('button', { name: 'Add member' })).not.toBeInTheDocument()
    expect(within(membersList()).queryByRole('button', { name: 'Remove Olga' })).not.toBeInTheDocument()
    await userEvent.click(within(membersList()).getByRole('button', { name: 'Leave' }))
    await waitFor(() => expect(callsOf('RemoveProjectMember')).toEqual([{ projectId: 'p1', userId: member.id }]))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('offers no changes in an archived project', async () => {
    serve(signedInAs(owner, [project({ archivedAt: '2026-01-01T00:00:00Z' })]))
    renderAt('/p/YLK/settings')
    await screen.findByText('Olga (you)')
    expect(within(membersList()).getByText('Andrii')).toBeInTheDocument()
    expect(within(membersList()).queryByRole('button')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Add member' })).not.toBeInTheDocument()
  })

  it('admin removes others and adds members', async () => {
    serve({ ...signedInAs(owner), RemoveProjectMember: removed })
    renderAt('/p/YLK/settings')
    await screen.findByText('Olga (you)')
    expect(screen.getByRole('button', { name: 'Add member' })).toBeInTheDocument()
    await userEvent.click(within(membersList()).getByRole('button', { name: 'Remove Andrii' }))
    await waitFor(() => expect(callsOf('RemoveProjectMember')).toEqual([{ projectId: 'p1', userId: member.id }]))
  })

  it('admin removing a member of a private project sees what it takes away first', async () => {
    serve({ ...signedInAs(owner, [project({ visibility: 'PRIVATE' })]), ProjectRemovalImpact: impact(1, 3), RemoveProjectMember: removed })
    renderAt('/p/YLK/settings')
    await userEvent.click(await within(await screen.findByRole('list', { name: 'Members' })).findByRole('button', { name: 'Remove Andrii' }))
    const dialog = await screen.findByRole('dialog', { name: 'Remove Andrii?' })
    expect(await within(dialog).findByText('3 issues will be unassigned.')).toBeInTheDocument()
    expect(within(dialog).getByText('Andrii will no longer see this project or its issues.')).toBeInTheDocument()
    expect(callsOf('ProjectRemovalImpact')).toEqual([{ id: 'p1', userId: member.id }])
    expect(callsOf('RemoveProjectMember')).toEqual([])
    await userEvent.click(within(dialog).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(callsOf('RemoveProjectMember')).toEqual([{ projectId: 'p1', userId: member.id }]))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('uses the singular for one issue and skips the access line for a user who still sees it', async () => {
    serve({ ...signedInAs(owner, [project({ visibility: 'PRIVATE' })]), ProjectRemovalImpact: impact(0, 1) })
    renderAt('/p/YLK/settings')
    await userEvent.click(await within(await screen.findByRole('list', { name: 'Members' })).findByRole('button', { name: 'Remove Andrii' }))
    const dialog = await screen.findByRole('dialog', { name: 'Remove Andrii?' })
    expect(await within(dialog).findByText('1 issue will be unassigned.')).toBeInTheDocument()
    expect(within(dialog).queryByText(/no longer see/)).not.toBeInTheDocument()
  })

  it('a member leaving a private project confirms and lands on the projects list', async () => {
    serve({
      ...signedInAs(member, [project({ visibility: 'PRIVATE' })]),
      ProjectRemovalImpact: impact(1, 2),
      RemoveProjectMember: removed,
      BrowseProjects: () => ({ projects: { nodes: [] } }),
    })
    renderAt('/p/YLK/settings')
    await userEvent.click(await within(await screen.findByRole('list', { name: 'Members' })).findByRole('button', { name: 'Leave' }))
    const dialog = await screen.findByRole('dialog', { name: 'Leave Yalkos?' })
    expect(await within(dialog).findByText('2 issues will be unassigned.')).toBeInTheDocument()
    expect(within(dialog).getByText('You will no longer see this project or its issues.')).toBeInTheDocument()
    expect(callsOf('ProjectRemovalImpact')).toEqual([{ id: 'p1', userId: member.id }])
    await userEvent.click(within(dialog).getByRole('button', { name: 'Leave' }))
    await waitFor(() => expect(callsOf('RemoveProjectMember')).toEqual([{ projectId: 'p1', userId: member.id }]))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/projects$/))
    expect(screen.queryByText('Project not found')).not.toBeInTheDocument()
  })

  it('cancel keeps the member', async () => {
    serve({ ...signedInAs(owner, [project({ visibility: 'PRIVATE' })]), ProjectRemovalImpact: impact(1, 0) })
    renderAt('/p/YLK/settings')
    await userEvent.click(await within(await screen.findByRole('list', { name: 'Members' })).findByRole('button', { name: 'Remove Andrii' }))
    const dialog = await screen.findByRole('dialog', { name: 'Remove Andrii?' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(callsOf('RemoveProjectMember')).toEqual([])
  })
})
