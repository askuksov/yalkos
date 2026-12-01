import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { request } from '../api/client'
import { formatDateTime } from '../lib/date'
import { renderAt } from '../test/render'
import { serve } from '../test/serve'

vi.mock('../api/client', async (orig) => {
  const actual = await orig<typeof import('../api/client')>()
  return { ...actual, request: vi.fn() }
})

const owner = { id: 'u1', name: 'Olga', email: 'o@example.com', role: 'OWNER', disabled: false }
const inviteURL = 'http://localhost/invite/t0ken'
const expiresAt = '2026-12-06T10:00:00Z'

beforeEach(() => {
  vi.mocked(request).mockReset()
  serve({
    Projects: () => ({ projects: { nodes: [] } }),
    SetupStatus: () => ({ setupStatus: { needed: false } }),
    Viewer: () => ({ viewer: owner }),
    Members: () => ({ members: [owner] }),
    Invites: () => ({ invites: [{ id: 'i1', role: 'MEMBER', expiresAt }] }),
    CreateInvite: () => ({ createInvite: { url: inviteURL, invite: { id: 'i2' } } }),
  })
})

afterEach(() => {
  Reflect.deleteProperty(document, 'execCommand')
  Reflect.deleteProperty(navigator, 'clipboard')
})

async function createInvite(user: ReturnType<typeof userEvent.setup>) {
  renderAt('/settings/members')
  await user.click(await screen.findByRole('button', { name: 'Create invite link' }))
  await screen.findByText(inviteURL)
}

describe('MembersPage', () => {
  it('lists pending invites in a table', async () => {
    renderAt('/settings/members')
    const header = await screen.findByRole('columnheader', { name: 'Expires' })
    const table = header.closest('table')!
    const row = within(table).getByText(formatDateTime(expiresAt)).closest('tr')!
    expect(within(row).getByText('member')).toBeInTheDocument()
    expect(within(row).getByRole('button', { name: 'Revoke member invite' })).toBeInTheDocument()
    expect(within(table).getByRole('columnheader', { name: 'Actions' })).toBeInTheDocument()
  })

  it('copies the invite link', async () => {
    const user = userEvent.setup()
    const writeText = vi.fn(async () => undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    await createInvite(user)
    await user.click(screen.getByRole('button', { name: 'Copy invite link' }))
    expect(writeText).toHaveBeenCalledWith(inviteURL)
  })

  it('shows a status when the invite link cannot be copied', async () => {
    const user = userEvent.setup()
    const writeText = vi.fn(async () => Promise.reject(new Error('denied')))
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    Object.defineProperty(document, 'execCommand', { value: vi.fn(() => false), configurable: true, writable: true })
    await createInvite(user)
    await user.click(screen.getByRole('button', { name: 'Copy invite link' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Copy failed: select the text and copy it manually.')
  })
})
