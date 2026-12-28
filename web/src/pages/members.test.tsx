import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { request } from '../api/client'
import { formatDateTime } from '../lib/date'
import { renderAt } from '../test/render'
import { callsOf, serve } from '../test/serve'

vi.mock('../api/client', async (orig) => {
  const actual = await orig<typeof import('../api/client')>()
  return { ...actual, request: vi.fn() }
})

const owner = { id: 'u1', name: 'Olga', email: 'o@example.com', role: 'OWNER', disabled: false }
const inviteURL = 'http://localhost/invite/t0ken'
const expiresAt = '2026-12-06T10:00:00Z'

const twoFactor = (over: Record<string, unknown> = {}) => ({ available: true, enabled: true, required: false, recoveryCodesLeft: 10, ...over })

const person = (id: string, name: string, over: Record<string, unknown> = {}) => ({
  id, name, email: `${id}@example.com`, role: 'MEMBER', disabled: false, twoFactorEnabled: false, ...over,
})

beforeEach(() => {
  vi.mocked(request).mockReset()
  serve({
    Projects: () => ({ projects: { nodes: [] } }),
    SetupStatus: () => ({ setupStatus: { needed: false, emailEnabled: false } }),
    Viewer: () => ({ viewer: owner }),
    Members: () => ({ members: [owner] }),
    Invites: () => ({ invites: [{ id: 'i1', role: 'MEMBER', expiresAt }] }),
    CreateInvite: () => ({ createInvite: { url: inviteURL, emailQueued: false, invite: { id: 'i2' } } }),
    TwoFactorStatus: () => ({ twoFactorStatus: twoFactor() }),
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

  it('sends the invite to an email address', async () => {
    const user = userEvent.setup()
    serve({
      Projects: () => ({ projects: { nodes: [] } }),
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      Viewer: () => ({ viewer: owner }),
      Members: () => ({ members: [owner] }),
      Invites: () => ({ invites: [] }),
      CreateInvite: () => ({ createInvite: { url: inviteURL, emailQueued: true, invite: { id: 'i2' } } }),
    })
    renderAt('/settings/members')
    await user.type(await screen.findByLabelText('Email'), 'new@example.com')
    await user.click(screen.getByRole('button', { name: 'Create invite link' }))
    expect(await screen.findByText('Invite sent to new@example.com')).toBeInTheDocument()
    expect(screen.getByText(inviteURL)).toBeInTheDocument()
    expect(callsOf('CreateInvite')).toEqual([{ role: 'MEMBER', days: 7, email: 'new@example.com' }])
  })

  it('says to send the link yourself when email is not configured', async () => {
    const user = userEvent.setup()
    renderAt('/settings/members')
    await user.type(await screen.findByLabelText('Email'), 'new@example.com')
    await user.click(screen.getByRole('button', { name: 'Create invite link' }))
    expect(await screen.findByText('Email is not configured. Copy the link and send it yourself.')).toBeInTheDocument()
    expect(screen.getByText(inviteURL)).toBeInTheDocument()
    expect(screen.queryByText(/Invite sent to/)).not.toBeInTheDocument()
  })

  it('says the invite email is sent when email is set up', async () => {
    serve({
      Projects: () => ({ projects: { nodes: [] } }),
      SetupStatus: () => ({ setupStatus: { needed: false, emailEnabled: true } }),
      Viewer: () => ({ viewer: owner }),
      Members: () => ({ members: [owner] }),
      Invites: () => ({ invites: [] }),
    })
    renderAt('/settings/members')
    expect(await screen.findByText('Optional: the link is emailed to this address.')).toBeInTheDocument()
    expect(screen.getByLabelText('Email')).toHaveAccessibleDescription('Optional: the link is emailed to this address.')
  })

  it('says the address is only saved when email is off', async () => {
    renderAt('/settings/members')
    const hint = 'Optional: saved for the invite page; email is not configured.'
    expect(await screen.findByText(hint)).toBeInTheDocument()
    expect(screen.getByLabelText('Email')).toHaveAccessibleDescription(hint)
    expect(screen.queryByText('Optional: the link is emailed to this address.')).not.toBeInTheDocument()
  })

  it('creates a link without an email', async () => {
    const user = userEvent.setup()
    await createInvite(user)
    expect(callsOf('CreateInvite')).toEqual([{ role: 'MEMBER', days: 7, email: null }])
    expect(screen.queryByText('Email is not configured. Copy the link and send it yourself.')).not.toBeInTheDocument()
  })

  it('shows the email and its status in the invite list', async () => {
    serve({
      Projects: () => ({ projects: { nodes: [] } }),
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      Viewer: () => ({ viewer: owner }),
      Members: () => ({ members: [owner] }),
      Invites: () => ({
        invites: [
          { id: 'i1', role: 'MEMBER', expiresAt, email: 'a@example.com', emailStatus: 'PENDING', emailError: null },
          { id: 'i2', role: 'MEMBER', expiresAt, email: 'b@example.com', emailStatus: 'SENT', emailError: null },
          { id: 'i3', role: 'MEMBER', expiresAt, email: 'c@example.com', emailStatus: 'FAILED', emailError: '550 no such user' },
          { id: 'i4', role: 'MEMBER', expiresAt, email: null, emailStatus: null, emailError: null },
        ],
      }),
    })
    renderAt('/settings/members')
    const table = (await screen.findByRole('columnheader', { name: 'Expires' })).closest('table')!
    const row = (email: string) => within(table).getByText(email).closest('tr')!
    expect(within(row('a@example.com')).getByText('Sending')).toBeInTheDocument()
    expect(within(row('b@example.com')).getByText('Sent')).toBeInTheDocument()
    expect(within(row('c@example.com')).getByText('Failed')).toHaveAttribute('title', '550 no such user')
    expect(within(table).getAllByRole('row')).toHaveLength(5)
  })

  describe('while an invite email is sending', () => {
    const now = new Date('2026-12-08T12:00:00Z')
    const minutesAgo = (m: number) => new Date(now.getTime() - m * 60_000).toISOString()

    afterEach(() => {
      vi.useRealTimers()
    })

    // renderInvites shows the list with one invite; the returned function
    // advances the clock by ms and counts the invite reloads meanwhile.
    async function renderInvites(emailStatus: string | null, createdAt: string) {
      vi.useFakeTimers({ shouldAdvanceTime: true })
      vi.setSystemTime(now)
      serve({
        Projects: () => ({ projects: { nodes: [] } }),
        SetupStatus: () => ({ setupStatus: { needed: false } }),
        Viewer: () => ({ viewer: owner }),
        Members: () => ({ members: [owner] }),
        Invites: () => ({
          invites: [{ id: 'i1', role: 'MEMBER', createdAt, expiresAt, email: 'a@example.com', emailStatus, emailError: null }],
        }),
      })
      renderAt('/settings/members')
      await screen.findByText('a@example.com')
      return async (ms: number) => {
        const before = callsOf('Invites').length
        await act(() => vi.advanceTimersByTimeAsync(ms))
        return callsOf('Invites').length - before
      }
    }

    it('reloads the invites every 5 s right after the invite', async () => {
      const readsAfter = await renderInvites('PENDING', minutesAgo(1))
      expect(await readsAfter(5_000)).toBe(1)
    })

    it('reloads every 30 s once the invite is older', async () => {
      const readsAfter = await renderInvites('PENDING', minutesAgo(3))
      expect(await readsAfter(25_000)).toBe(0)
      expect(await readsAfter(5_000)).toBe(1)
    })

    it('does not reload once no email is pending', async () => {
      const readsAfter = await renderInvites('SENT', minutesAgo(1))
      expect(await readsAfter(30_000)).toBe(0)
    })
  })
})

describe('MembersPage two-factor authentication', () => {
  const switchName = 'Require two-factor authentication for everyone'
  const team = [
    { ...owner, twoFactorEnabled: true },
    person('u2', 'Ann'),
    person('u3', 'Bob'),
    person('u4', 'Cid', { twoFactorEnabled: true }),
    person('u5', 'Dan', { disabled: true }),
  ]

  function serveTeam(viewer: Record<string, unknown>, status: () => Record<string, unknown> = () => twoFactor(), members: unknown[] = team) {
    serve({
      Projects: () => ({ projects: { nodes: [] } }),
      SetupStatus: () => ({ setupStatus: { needed: false, emailEnabled: false } }),
      Viewer: () => ({ viewer }),
      Members: () => ({ members }),
      Invites: () => ({ invites: [] }),
      TwoFactorStatus: () => ({ twoFactorStatus: status() }),
      SetTwoFactorRequired: (vars) => ({ setTwoFactorRequired: { required: vars?.required } }),
    })
  }

  const cellsOf = async (name: string) => {
    const row = (await screen.findByRole('cell', { name })).closest('tr')!
    return within(row)
  }

  it('members show 2FA column for admins', async () => {
    serveTeam({ ...owner, id: 'u9', role: 'ADMIN' })
    renderAt('/settings/members')
    expect((await cellsOf('Ann')).getByRole('cell', { name: 'Off' })).toBeInTheDocument()
    expect((await cellsOf('Cid')).getByRole('cell', { name: 'On' })).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: '2FA' })).toBeInTheDocument()
    expect(screen.queryByRole('switch', { name: switchName })).not.toBeInTheDocument()
  })

  it('member does not see the column', async () => {
    serveTeam({ ...owner, id: 'u2', role: 'MEMBER' })
    renderAt('/settings/members')
    await cellsOf('Cid')
    expect(screen.queryByRole('columnheader', { name: '2FA' })).not.toBeInTheDocument()
    expect(screen.queryByRole('cell', { name: 'Off' })).not.toBeInTheDocument()
    expect(screen.queryByRole('switch', { name: switchName })).not.toBeInTheDocument()
    expect(callsOf('TwoFactorStatus')).toEqual([])
  })

  it('owner switch disabled without own 2FA', async () => {
    serveTeam(owner, () => twoFactor({ enabled: false }))
    renderAt('/settings/members')
    const toggle = await screen.findByRole('switch', { name: switchName })
    expect(toggle).toBeDisabled()
    expect(toggle).not.toBeChecked()
    expect(toggle).toHaveAccessibleDescription('Turn on your own two-factor authentication first.')
    expect(screen.getByRole('link', { name: 'Turn on your own two-factor authentication' })).toHaveAttribute('href', '/settings/security')
  })

  it('owner switch disabled without a server key', async () => {
    serveTeam(owner, () => twoFactor({ available: false, enabled: false }))
    renderAt('/settings/members')
    const toggle = await screen.findByRole('switch', { name: switchName })
    expect(toggle).toBeDisabled()
    expect(toggle).toHaveAccessibleDescription('The server has no secret key.')
    expect(screen.queryByRole('link', { name: 'Turn on your own two-factor authentication' })).not.toBeInTheDocument()
  })

  it('owner turns the requirement on after confirming', async () => {
    const user = userEvent.setup()
    let required = false
    serveTeam(owner, () => twoFactor({ required }))
    renderAt('/settings/members')
    const toggle = await screen.findByRole('switch', { name: switchName })
    await cellsOf('Ann')
    await user.click(toggle)
    const dialog = await screen.findByRole('dialog', { name: 'Require two-factor authentication?' })
    expect(within(dialog).getByText('2 members do not have two-factor authentication. They must set it up before they can continue.')).toBeInTheDocument()
    expect(callsOf('SetTwoFactorRequired')).toEqual([])
    expect(toggle).not.toBeChecked()

    const reads = callsOf('Members').length
    required = true
    await user.click(within(dialog).getByRole('button', { name: 'Require' }))
    await waitFor(() => expect(toggle).toBeChecked())
    expect(callsOf('SetTwoFactorRequired')).toEqual([{ required: true }])
    expect(callsOf('Members').length).toBeGreaterThan(reads)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('keeps the dialog open while the requirement is being saved', async () => {
    const user = userEvent.setup()
    serve({
      Projects: () => ({ projects: { nodes: [] } }),
      SetupStatus: () => ({ setupStatus: { needed: false, emailEnabled: false } }),
      Viewer: () => ({ viewer: owner }),
      Members: () => ({ members: team }),
      Invites: () => ({ invites: [] }),
      TwoFactorStatus: () => ({ twoFactorStatus: twoFactor() }),
      SetTwoFactorRequired: () => new Promise<never>(() => {}),
    })
    renderAt('/settings/members')
    await cellsOf('Ann')
    await user.click(await screen.findByRole('switch', { name: switchName }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Require' }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDisabled())
    // Esc, the close button and a backdrop click.
    fireEvent.keyDown(dialog, { key: 'Escape' })
    await user.click(within(dialog).getByRole('button', { name: 'Close' }))
    fireEvent.mouseDown(dialog)
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('says when every active member already has it', async () => {
    const user = userEvent.setup()
    serveTeam(owner, () => twoFactor(), [team[0], team[3], team[4]])
    renderAt('/settings/members')
    await cellsOf('Cid')
    await user.click(await screen.findByRole('switch', { name: switchName }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Every active member already has two-factor authentication.')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(callsOf('SetTwoFactorRequired')).toEqual([])
  })

  it('owner turns the requirement off without confirming', async () => {
    const user = userEvent.setup()
    let required = true
    // Turning off stays possible without a key or own two-factor authentication.
    serveTeam(owner, () => twoFactor({ required, available: false, enabled: false }))
    renderAt('/settings/members')
    const toggle = await screen.findByRole('switch', { name: switchName })
    expect(toggle).toBeChecked()
    expect(toggle).toBeEnabled()
    required = false
    await user.click(toggle)
    await waitFor(() => expect(toggle).not.toBeChecked())
    expect(callsOf('SetTwoFactorRequired')).toEqual([{ required: false }])
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})
