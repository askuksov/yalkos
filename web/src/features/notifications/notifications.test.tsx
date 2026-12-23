import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../../api/client'
import { member, owner, signedInAs } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

const categories = ['ASSIGNMENTS', 'MENTIONS', 'COMMENTS', 'STATES', 'DUE_DATES']
const defaults: Record<string, Record<string, boolean>> = {
  ASSIGNMENTS: { inbox: true, email: true, channel: true },
  MENTIONS: { inbox: true, email: true, channel: true },
  COMMENTS: { inbox: true, email: false, channel: false },
  STATES: { inbox: true, email: false, channel: false },
  DUE_DATES: { inbox: true, email: true, channel: true },
}

type Channel = {
  id: string
  kind: string
  name: string
  target: string
  lastSuccessAt: string | null
  lastErrorAt: string | null
  lastError: string | null
  createdAt: string
}

function channel(over: Partial<Channel> = {}): Channel {
  return {
    id: 'c1',
    kind: 'NTFY',
    name: 'My ntfy',
    target: 'ntfy.sh/yalkos-olga',
    lastSuccessAt: null,
    lastErrorAt: null,
    lastError: null,
    createdAt: '2026-12-20T10:00:00Z',
    ...over,
  }
}

type Options = {
  emailAvailable?: boolean
  channels?: Channel[]
  telegram?: { configured: boolean; botUsername: string | null }
  extra?: Record<string, (vars: Record<string, unknown> | undefined) => unknown>
}

/** A server with mutable channels and choices; prefs cover every category for the inbox, email and each channel. */
function notificationServer(opts: Options = {}) {
  const state = { channels: opts.channels ?? [channel()], emailAvailable: opts.emailAvailable ?? true, prefs: new Map<string, boolean>() }
  const key = (category: string, target: string) => `${category}|${target}`
  const prefsFor = () =>
    categories.flatMap((category) =>
      ['inbox', 'email', ...state.channels.map((c) => c.id)].map((target) => ({
        category,
        target,
        enabled: state.prefs.get(key(category, target)) ?? defaults[category][target === 'inbox' || target === 'email' ? target : 'channel'],
      })),
    )
  serve({
    ...signedInAs(owner),
    NotificationSettings: () => ({ notificationSettings: { emailAvailable: state.emailAvailable, prefs: prefsFor() } }),
    NotificationChannels: () => ({ notificationChannels: state.channels }),
    Telegram: () => ({ telegram: opts.telegram ?? { configured: false, botUsername: null } }),
    SetNotificationPref: (vars) => {
      state.prefs.set(key(String(vars?.category), String(vars?.target)), Boolean(vars?.enabled))
      return { setNotificationPref: { category: vars?.category, target: vars?.target, enabled: vars?.enabled } }
    },
    ...opts.extra,
  })
  return state
}

async function openPage() {
  const view = renderAt('/settings/notifications')
  await screen.findByRole('table', { name: 'Notification choices' })
  return view
}

beforeEach(() => {
  mocked.mockReset()
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('notification settings', () => {
  it('matrix shows defaults', async () => {
    notificationServer()
    await openPage()
    const table = screen.getByRole('table', { name: 'Notification choices' })
    const headers = within(table).getAllByRole('columnheader').map((h) => h.textContent)
    expect(headers).toEqual(['Event', 'Inbox', 'Email', 'My ntfy'])
    expect(within(table).getAllByRole('row')).toHaveLength(6)
    expect(screen.getByRole('checkbox', { name: 'Assignments: Inbox' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Comments: Inbox' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Comments: Email' })).not.toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'State changes: My ntfy' })).not.toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Due dates: My ntfy' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Comments: Email' })).toBeEnabled()
  })

  it('is open to a member and linked from the settings navigation', async () => {
    serve({
      ...signedInAs(member),
      NotificationSettings: () => ({ notificationSettings: { emailAvailable: true, prefs: [] } }),
      NotificationChannels: () => ({ notificationChannels: [] }),
      Telegram: () => ({ telegram: { configured: false, botUsername: null } }),
    })
    const { router } = renderAt('/settings/notifications')
    expect(await screen.findByRole('heading', { level: 1, name: 'Notifications' })).toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: 'Main' })
    expect(within(nav).getByRole('link', { name: 'Notifications' })).toHaveAttribute('href', '/settings/notifications')
    expect(router.state.location.pathname).toBe('/settings/notifications')
  })

  it('toggle saves pref', async () => {
    notificationServer()
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('checkbox', { name: 'Comments: Email' }))
    expect(screen.getByRole('checkbox', { name: 'Comments: Email' })).toBeChecked()
    await waitFor(() => expect(callsOf('SetNotificationPref')).toEqual([{ category: 'COMMENTS', target: 'email', enabled: true }]))
    await user.click(screen.getByRole('checkbox', { name: 'Assignments: My ntfy' }))
    await waitFor(() => expect(callsOf('SetNotificationPref')[1]).toEqual({ category: 'ASSIGNMENTS', target: 'c1', enabled: false }))
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'Assignments: My ntfy' })).not.toBeChecked())
  })

  it('an inbox toggle refreshes the inbox badge, another toggle does not', async () => {
    notificationServer()
    const user = userEvent.setup()
    await openPage()
    await waitFor(() => expect(callsOf('InboxUnreadCount').length).toBeGreaterThan(0))
    const before = callsOf('InboxUnreadCount').length
    await user.click(screen.getByRole('checkbox', { name: 'Comments: Email' }))
    await waitFor(() => expect(callsOf('SetNotificationPref')).toHaveLength(1))
    await waitFor(() => expect(callsOf('NotificationSettings').length).toBeGreaterThan(1))
    expect(callsOf('InboxUnreadCount')).toHaveLength(before)
    await user.click(screen.getByRole('checkbox', { name: 'Comments: Inbox' }))
    await waitFor(() => expect(callsOf('SetNotificationPref')[1]).toEqual({ category: 'COMMENTS', target: 'inbox', enabled: false }))
    await waitFor(() => expect(callsOf('InboxUnreadCount').length).toBe(before + 1))
  })

  it('toggle reverts and tells why when saving fails', async () => {
    notificationServer({
      extra: {
        SetNotificationPref: () => {
          throw new GraphQLRequestError('INTERNAL_ERROR', 'boom')
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('checkbox', { name: 'Comments: Email' }))
    expect(await screen.findByText('Something went wrong on the server. Try again.')).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Comments: Email' })).not.toBeChecked()
  })

  it('email column disabled when email off', async () => {
    notificationServer({ emailAvailable: false })
    await openPage()
    expect(screen.getByText('Email is not configured on this server')).toBeInTheDocument()
    for (const name of ['Assignments: Email', 'Comments: Email', 'Due dates: Email']) {
      expect(screen.getByRole('checkbox', { name })).toBeDisabled()
    }
    expect(screen.getByRole('checkbox', { name: 'Assignments: Inbox' })).toBeEnabled()
    expect(screen.getByRole('checkbox', { name: 'Assignments: My ntfy' })).toBeEnabled()
  })

  it('add Discord channel', async () => {
    const state = notificationServer({
      channels: [],
      extra: {
        CreateNotificationChannel: (vars) => {
          const input = vars?.input as Record<string, string>
          const created = channel({ id: 'c2', kind: input.kind, name: input.name, target: 'discord.com/api/webhooks/…' })
          state.channels = [created]
          return { createNotificationChannel: { channel: created, secret: null } }
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Add channel' }))
    await user.selectOptions(screen.getByLabelText('Type'), 'DISCORD')
    expect(screen.queryByLabelText('Topic')).not.toBeInTheDocument()
    await user.type(screen.getByLabelText('Name (optional)'), 'Team room')
    await user.type(screen.getByLabelText('Webhook URL'), ' https://discord.com/api/webhooks/1/abc ')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    await waitFor(() =>
      expect(callsOf('CreateNotificationChannel')).toEqual([
        { input: { kind: 'DISCORD', name: 'Team room', url: 'https://discord.com/api/webhooks/1/abc' } },
      ]),
    )
    expect(await screen.findByText('discord.com/api/webhooks/…', { exact: false })).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Assignments: Team room' })).toBeChecked()
    expect(screen.queryByLabelText('Type')).not.toBeInTheDocument()
  })

  it('add ntfy channel sends server, topic and token only when typed', async () => {
    notificationServer({
      channels: [],
      extra: {
        CreateNotificationChannel: () => ({ createNotificationChannel: { channel: channel(), secret: null } }),
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Add channel' }))
    await user.selectOptions(screen.getByLabelText('Type'), 'NTFY')
    expect(screen.queryByLabelText('Webhook URL')).not.toBeInTheDocument()
    await user.type(screen.getByLabelText('Topic'), 'yalkos-olga')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    await waitFor(() => expect(callsOf('CreateNotificationChannel')).toEqual([{ input: { kind: 'NTFY', topic: 'yalkos-olga' } }]))
  })

  it('shows what is wrong with a field', async () => {
    notificationServer({
      channels: [],
      extra: {
        CreateNotificationChannel: () => {
          throw new GraphQLRequestError('INVALID_INPUT', 'bad', { field: 'url', reason: 'not_allowed' })
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Add channel' }))
    await user.type(screen.getByLabelText('Webhook URL'), 'http://10.0.0.1/x')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    expect(await screen.findByText('This address is not allowed')).toBeInTheDocument()
    expect(screen.getByLabelText('Webhook URL')).toHaveValue('http://10.0.0.1/x')
  })

  it('webhook secret shown once', async () => {
    const state = notificationServer({
      channels: [],
      extra: {
        CreateNotificationChannel: () => {
          const created = channel({ id: 'c3', kind: 'WEBHOOK', name: 'Webhook', target: 'example.com/hook' })
          state.channels = [created]
          return { createNotificationChannel: { channel: created, secret: 'whsec_abc123' } }
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Add channel' }))
    await user.selectOptions(screen.getByLabelText('Type'), 'WEBHOOK')
    await user.type(screen.getByLabelText('URL'), 'https://example.com/hook')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    expect(await screen.findByText('whsec_abc123')).toBeInTheDocument()
    expect(screen.getByText(/shown only once/i)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Copy signing secret' }))
    await waitFor(async () => expect(await navigator.clipboard.readText()).toBe('whsec_abc123'))
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByText('whsec_abc123')).not.toBeInTheDocument()
    expect(await screen.findByText('example.com/hook', { exact: false })).toBeInTheDocument()
  })

  it('keeps Cancel disabled while a channel is being added, so its secret is not lost', async () => {
    const reply = deferred<unknown>()
    const state = notificationServer({
      channels: [],
      extra: {
        CreateNotificationChannel: async () => {
          await reply.promise
          const created = channel({ id: 'c3', kind: 'WEBHOOK', name: 'Webhook', target: 'example.com/hook' })
          state.channels = [created]
          return { createNotificationChannel: { channel: created, secret: 'whsec_late' } }
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Add channel' }))
    await user.selectOptions(screen.getByLabelText('Type'), 'WEBHOOK')
    await user.type(screen.getByLabelText('URL'), 'https://example.com/hook')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    await waitFor(() => expect(callsOf('CreateNotificationChannel')).toHaveLength(1))
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    await act(async () => reply.resolve(undefined))
    expect(await screen.findByText('whsec_late')).toBeInTheDocument()
  })

  it('saves quick clicks on one cell in order', async () => {
    const first = deferred<unknown>()
    const state = notificationServer({
      extra: {
        SetNotificationPref: async (vars) => {
          if (callsOf('SetNotificationPref').length === 1) await first.promise
          state.prefs.set(`${String(vars?.category)}|${String(vars?.target)}`, Boolean(vars?.enabled))
          return { setNotificationPref: { category: vars?.category, target: vars?.target, enabled: vars?.enabled } }
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    const box = () => screen.getByRole('checkbox', { name: 'Comments: Email' })
    await user.click(box())
    await user.click(box())
    expect(box()).not.toBeChecked()
    await waitFor(() => expect(callsOf('SetNotificationPref')).toHaveLength(1))
    // The second save waits for the first one's answer.
    await new Promise((r) => setTimeout(r, 50))
    expect(callsOf('SetNotificationPref')).toHaveLength(1)
    await act(async () => first.resolve(undefined))
    await waitFor(() =>
      expect(callsOf('SetNotificationPref')).toEqual([
        { category: 'COMMENTS', target: 'email', enabled: true },
        { category: 'COMMENTS', target: 'email', enabled: false },
      ]),
    )
    await waitFor(() => expect(state.prefs.get('COMMENTS|email')).toBe(false))
    await waitFor(() => expect(callsOf('NotificationSettings').length).toBeGreaterThan(1))
    expect(box()).not.toBeChecked()
  })

  it('says that an address must be https', async () => {
    notificationServer({
      channels: [],
      extra: {
        CreateNotificationChannel: () => {
          throw new GraphQLRequestError('INVALID_INPUT', 'bad', { field: 'url', reason: 'invalid_format' })
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Add channel' }))
    await user.type(screen.getByLabelText('Webhook URL'), 'http://example.com/x')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    expect(await screen.findByText('Use an absolute https URL (http only if the server allows private addresses)')).toBeInTheDocument()
  })

  it('test send shows error', async () => {
    notificationServer({
      channels: [channel(), channel({ id: 'c2', name: 'Team room', kind: 'DISCORD', target: 'discord.com/api/webhooks/…' })],
      extra: {
        TestNotificationChannel: (vars) => (vars?.id === 'c2' ? { testNotificationChannel: { ok: false, error: 'HTTP 404' } } : { testNotificationChannel: { ok: true, error: null } }),
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Send test to Team room' }))
    expect(await screen.findByText('Test failed: HTTP 404')).toBeInTheDocument()
    expect(callsOf('TestNotificationChannel')).toEqual([{ id: 'c2' }])
    await user.click(screen.getByRole('button', { name: 'Send test to My ntfy' }))
    expect(await screen.findByText('Test message sent')).toBeInTheDocument()
  })

  it('shows the last result of a channel', async () => {
    const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
    notificationServer({
      channels: [
        channel({ lastSuccessAt: ago(5) }),
        channel({ id: 'c2', name: 'Broken', kind: 'SLACK', target: 'hooks.slack.com/…', lastSuccessAt: ago(300), lastErrorAt: ago(2), lastError: 'HTTP 410' }),
        channel({ id: 'c3', name: 'New', kind: 'DISCORD', target: 'discord.com/…' }),
      ],
    })
    await openPage()
    expect(screen.getByText('Last sent 5 min ago')).toBeInTheDocument()
    expect(screen.getByText('Error: HTTP 410')).toBeInTheDocument()
    expect(screen.getByText('Nothing sent yet')).toBeInTheDocument()
  })

  it('rename saves the new name', async () => {
    const state = notificationServer({
      extra: {
        RenameNotificationChannel: (vars) => {
          state.channels = state.channels.map((c) => (c.id === vars?.id ? { ...c, name: String(vars?.name) } : c))
          return { renameNotificationChannel: state.channels[0] }
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Rename My ntfy' }))
    const input = screen.getByLabelText('Name')
    await user.clear(input)
    await user.type(input, 'Phone{Enter}')
    await waitFor(() => expect(callsOf('RenameNotificationChannel')).toEqual([{ id: 'c1', name: 'Phone' }]))
    expect(await screen.findByRole('checkbox', { name: 'Assignments: Phone' })).toBeInTheDocument()
  })

  it('remove asks to confirm', async () => {
    const confirm = vi.spyOn(window, 'confirm')
    const state = notificationServer({
      extra: {
        DeleteNotificationChannel: () => {
          state.channels = []
          return { deleteNotificationChannel: true }
        },
      },
    })
    const user = userEvent.setup()
    await openPage()
    await user.click(screen.getByRole('button', { name: 'Remove My ntfy' }))
    const dialog = await screen.findByRole('dialog', { name: 'Remove My ntfy?' })
    expect(callsOf('DeleteNotificationChannel')).toHaveLength(0)
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(callsOf('DeleteNotificationChannel')).toHaveLength(0)
    expect(screen.getByRole('checkbox', { name: 'Assignments: My ntfy' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Remove My ntfy' }))
    await user.click(within(await screen.findByRole('dialog', { name: 'Remove My ntfy?' })).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(callsOf('DeleteNotificationChannel')).toEqual([{ id: 'c1' }]))
    await waitFor(() => expect(screen.queryByRole('checkbox', { name: 'Assignments: My ntfy' })).not.toBeInTheDocument())
    expect(confirm).not.toHaveBeenCalled()
  })

  it('connect Telegram opens link and picks up the new channel', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    const state = notificationServer({
      channels: [],
      telegram: { configured: true, botUsername: 'yalkos_bot' },
      extra: { CreateTelegramLink: () => ({ createTelegramLink: 'https://t.me/yalkos_bot?start=code1' }) },
    })
    await openPage()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    await user.click(screen.getByRole('button', { name: 'Connect Telegram' }))
    expect(await screen.findByText('Waiting for Telegram…')).toBeInTheDocument()
    expect(open).toHaveBeenCalledWith('https://t.me/yalkos_bot?start=code1', '_blank', 'noopener')
    const before = callsOf('NotificationChannels').length

    await act(() => vi.advanceTimersByTimeAsync(3100))
    expect(callsOf('NotificationChannels').length).toBeGreaterThan(before)
    expect(screen.getByText('Waiting for Telegram…')).toBeInTheDocument()

    state.channels = [channel({ id: 'c9', kind: 'TELEGRAM', name: 'Telegram', target: '@anna' })]
    await act(() => vi.advanceTimersByTimeAsync(3100))
    expect(await screen.findByText('@anna', { exact: false })).toBeInTheDocument()
    expect(screen.queryByText('Waiting for Telegram…')).not.toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Assignments: Telegram' })).toBeInTheDocument()

    // Polling stops once the channel is there.
    const after = callsOf('NotificationChannels').length
    await act(() => vi.advanceTimersByTimeAsync(10_000))
    expect(callsOf('NotificationChannels').length).toBe(after)
  })

  it('does not wait for Telegram again after the connected channel is removed', async () => {
    vi.spyOn(window, 'open').mockReturnValue(null)
    const state = notificationServer({
      channels: [],
      telegram: { configured: true, botUsername: 'yalkos_bot' },
      extra: {
        CreateTelegramLink: () => ({ createTelegramLink: 'https://t.me/yalkos_bot?start=code1' }),
        DeleteNotificationChannel: () => {
          state.channels = []
          return { deleteNotificationChannel: true }
        },
      },
    })
    await openPage()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    await user.click(screen.getByRole('button', { name: 'Connect Telegram' }))
    expect(await screen.findByText('Waiting for Telegram…')).toBeInTheDocument()
    state.channels = [channel({ id: 'c9', kind: 'TELEGRAM', name: 'Telegram', target: '@anna' })]
    await act(() => vi.advanceTimersByTimeAsync(3100))
    expect(await screen.findByText('@anna', { exact: false })).toBeInTheDocument()
    expect(screen.queryByText('Waiting for Telegram…')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Remove Telegram' }))
    await user.click(within(await screen.findByRole('dialog', { name: 'Remove Telegram?' })).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(callsOf('DeleteNotificationChannel')).toEqual([{ id: 'c9' }]))
    await waitFor(() => expect(screen.queryByText('@anna', { exact: false })).not.toBeInTheDocument())
    expect(screen.queryByText('Waiting for Telegram…')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Connect Telegram' })).toBeEnabled()

    // No polling restarts, and no new 15-minute wait.
    const after = callsOf('NotificationChannels').length
    await act(() => vi.advanceTimersByTimeAsync(20_000))
    expect(callsOf('NotificationChannels').length).toBe(after)
    expect(screen.queryByText('Waiting for Telegram…')).not.toBeInTheDocument()
  })

  it('stops waiting for Telegram after 15 minutes', async () => {
    vi.spyOn(window, 'open').mockReturnValue(null)
    notificationServer({
      channels: [],
      telegram: { configured: true, botUsername: 'yalkos_bot' },
      extra: { CreateTelegramLink: () => ({ createTelegramLink: 'https://t.me/yalkos_bot?start=code1' }) },
    })
    await openPage()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    await user.click(screen.getByRole('button', { name: 'Connect Telegram' }))
    expect(await screen.findByText('Waiting for Telegram…')).toBeInTheDocument()
    await act(() => vi.advanceTimersByTimeAsync(15 * 60_000 + 1000))
    expect(screen.queryByText('Waiting for Telegram…')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Connect Telegram' })).toBeEnabled()
  })

  it('Telegram hidden when not configured', async () => {
    notificationServer({ telegram: { configured: false, botUsername: null } })
    await openPage()
    expect(screen.getByRole('button', { name: 'Add channel' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Connect Telegram' })).not.toBeInTheDocument()
    await userEvent.setup().click(screen.getByRole('button', { name: 'Add channel' }))
    expect(within(screen.getByLabelText('Type')).queryByRole('option', { name: 'Telegram' })).not.toBeInTheDocument()
  })
})
