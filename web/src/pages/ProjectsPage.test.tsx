import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { conn, member, owner, project, signedInAs } from '../test/fixtures'
import { renderAt } from '../test/render'
import { callsOf, mocked, serve } from '../test/serve'

vi.mock('../api/client', async (orig) => {
  const actual = await orig<typeof import('../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

const browse = (nodes: ReturnType<typeof project>[]) => () => ({
  projects: {
    nodes: nodes.map((p) => ({ id: p.id, key: p.key, name: p.name, description: '', icon: null, color: null, archivedAt: p.archivedAt, isMember: p.isMember, visibility: p.visibility, members: p.members })),
  },
})

const secret = (over: Record<string, unknown> = {}) => project({ id: 'p2', key: 'SEC', name: 'Secret', visibility: 'PRIVATE', ...over })

const rowOf = (name: string) => screen.getByRole('link', { name }).closest('li')!

describe('browse projects', () => {
  it('marks a private project and offers its member only Leave', async () => {
    serve({ ...signedInAs(member), BrowseProjects: browse([project(), secret()]) })
    renderAt('/projects')
    const link = await screen.findByRole('link', { name: 'Private project Secret' })
    const row = link.closest('li')!
    expect(within(row).getByRole('img', { name: 'Private project' })).toBeInTheDocument()
    expect(within(row).getByRole('button', { name: 'Leave' })).toBeInTheDocument()
    expect(within(rowOf('Yalkos')).queryByRole('img', { name: 'Private project' })).not.toBeInTheDocument()
  })

  it('offers no Join on a private project to a member who is not in it', async () => {
    serve({ ...signedInAs(member), BrowseProjects: browse([project({ isMember: false }), secret({ isMember: false })]) })
    renderAt('/projects')
    const row = (await screen.findByRole('link', { name: 'Private project Secret' })).closest('li')!
    expect(within(row).queryByRole('button', { name: 'Join' })).not.toBeInTheDocument()
    expect(within(rowOf('Yalkos')).getByRole('button', { name: 'Join' })).toBeInTheDocument()
  })

  it('offers admins Join on a private project', async () => {
    serve({ ...signedInAs(owner), BrowseProjects: browse([secret({ isMember: false })]), AddProjectMember: () => ({ addProjectMember: { id: 'p2', isMember: true } }) })
    renderAt('/projects')
    const row = (await screen.findByRole('link', { name: 'Private project Secret' })).closest('li')!
    await userEvent.click(within(row).getByRole('button', { name: 'Join' }))
    await waitFor(() => expect(callsOf('AddProjectMember')).toEqual([{ projectId: 'p2', userId: owner.id }]))
  })

  it('leaving a private project asks first', async () => {
    serve({
      ...signedInAs(member),
      BrowseProjects: browse([secret()]),
      ProjectRemovalImpact: () => ({ project: { id: 'p2', accessImpact: { usersLosingAccess: 1, issuesUnassigned: 4, milestonesLeadCleared: 0 } } }),
      RemoveProjectMember: () => ({ removeProjectMember: { id: 'p2', isMember: false } }),
    })
    renderAt('/projects')
    const row = (await screen.findByRole('link', { name: 'Private project Secret' })).closest('li')!
    await userEvent.click(within(row).getByRole('button', { name: 'Leave' }))
    const dialog = await screen.findByRole('dialog', { name: 'Leave Secret?' })
    expect(await within(dialog).findByText('4 issues will be unassigned.')).toBeInTheDocument()
    expect(callsOf('RemoveProjectMember')).toEqual([])
    await userEvent.click(within(dialog).getByRole('button', { name: 'Leave' }))
    await waitFor(() => expect(callsOf('RemoveProjectMember')).toEqual([{ projectId: 'p2', userId: member.id }]))
  })
})

describe('private project marks', () => {
  it('shows the lock in the sidebar and the project header, and the settings link to its members', async () => {
    serve({ ...signedInAs(member, [secret()]), IssueGroup: () => conn([]) })
    renderAt('/p/SEC')
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    const link = await within(nav).findByRole('link', { name: /Secret/ })
    expect(within(link).getByRole('img', { name: 'Private project' })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { level: 1, name: 'Private project Secret' })).toBeInTheDocument()
    expect(within(nav).getByRole('link', { name: 'Settings' })).toHaveAttribute('href', '/p/SEC/settings')
  })

  it('shows the lock in the settings and milestones headers; private members get their own notice', async () => {
    serve({ ...signedInAs(member, [secret()]), Milestones: () => ({ project: { id: 'p2', milestones: [] } }) })
    const { unmount } = renderAt('/p/SEC/settings')
    const heading = await screen.findByRole('heading', { level: 1, name: 'Private project Secret settings' })
    expect(within(heading).getByRole('img', { name: 'Private project' })).toBeInTheDocument()
    expect(document.title).toContain('Secret settings')
    expect(screen.getByText('Only owners and admins can change these settings. Members can add others.')).toBeInTheDocument()
    expect(screen.queryByText('Only owners and admins can change project settings.')).not.toBeInTheDocument()
    unmount()

    renderAt('/p/SEC/milestones')
    expect(await screen.findByRole('heading', { level: 1, name: 'Private project Secret milestones' })).toBeInTheDocument()
  })

  it('shows no lock for a workspace project', async () => {
    serve({ ...signedInAs(member), IssueGroup: () => conn([]) })
    renderAt('/p/YLK')
    expect(await screen.findByRole('heading', { level: 1, name: 'Yalkos' })).toBeInTheDocument()
    expect(screen.queryByRole('img', { name: 'Private project' })).not.toBeInTheDocument()
  })
})
