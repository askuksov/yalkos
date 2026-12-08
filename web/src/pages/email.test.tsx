import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../api/client'
import { member, owner, signedInAs } from '../test/fixtures'
import { renderAt } from '../test/render'
import { callsOf, mocked, serve } from '../test/serve'

vi.mock('../api/client', async (orig) => {
  const actual = await orig<typeof import('../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

function settings(over: Record<string, unknown> = {}) {
  return {
    enabled: true, host: 'smtp.example.com', port: 587, tls: 'STARTTLS', usernameSet: true,
    from: 'Yalkos <yalkos@example.com>', baseUrl: 'https://yalkos.example.com', baseUrlIsLocal: false,
    ...over,
  }
}

const off = {
  enabled: false, host: null, port: null, tls: null, usernameSet: false, from: null,
  baseUrl: 'http://localhost:8080', baseUrlIsLocal: true,
}

function handlers(extra: Record<string, (vars: Record<string, unknown> | undefined) => unknown> = {}, viewer = owner) {
  return { ...signedInAs(viewer), ...extra }
}

/** The value next to a label in the settings list. */
function valueOf(label: string) {
  return screen.getByText(label, { selector: 'dt' }).nextElementSibling
}

describe('email settings', () => {
  it('says email is off and links to the docs', async () => {
    serve(handlers({ EmailSettings: () => ({ emailSettings: off }) }))
    renderAt('/settings/email')
    expect(
      await screen.findByText('Email is off. Set SMTP_HOST and SMTP_FROM (YALKOS_SMTP_HOST and YALKOS_SMTP_FROM with Docker Compose).'),
    ).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'How to set up email' })).toHaveAttribute(
      'href',
      'https://github.com/askuksov/yalkos/blob/main/docs/install.md#email',
    )
    expect(screen.queryByRole('button', { name: 'Send test email' })).not.toBeInTheDocument()
    // The local base URL matters only when email is on.
    expect(screen.queryByText(/Links in emails point to/)).not.toBeInTheDocument()
  })

  it('shows the configuration without a warning for a public base URL', async () => {
    serve(handlers({ EmailSettings: () => ({ emailSettings: settings() }) }))
    renderAt('/settings/email')
    expect(await screen.findByRole('heading', { name: 'Email' })).toBeInTheDocument()
    await screen.findByText('smtp.example.com')
    expect(valueOf('Server')).toHaveTextContent('smtp.example.com')
    expect(valueOf('Port')).toHaveTextContent('587')
    expect(valueOf('Security')).toHaveTextContent('STARTTLS')
    expect(valueOf('From')).toHaveTextContent('Yalkos <yalkos@example.com>')
    expect(valueOf('Username')).toHaveTextContent('Set')
    expect(valueOf('Links start with')).toHaveTextContent('https://yalkos.example.com')
    expect(screen.queryByText(/Links in emails point to/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Email is off/)).not.toBeInTheDocument()
  })

  it('names the security mode and a missing username', async () => {
    serve(handlers({ EmailSettings: () => ({ emailSettings: settings({ tls: 'NONE', usernameSet: false }) }) }))
    renderAt('/settings/email')
    await screen.findByText('smtp.example.com')
    expect(valueOf('Security')).toHaveTextContent('None (unencrypted)')
    expect(valueOf('Username')).toHaveTextContent('Not set')
  })

  it('warns when links point to a local address', async () => {
    serve(handlers({
      EmailSettings: () => ({ emailSettings: settings({ baseUrl: 'http://localhost:8080', baseUrlIsLocal: true }) }),
    }))
    renderAt('/settings/email')
    expect(
      await screen.findByText('Links in emails point to http://localhost:8080. Set BASE_URL (YALKOS_BASE_URL with Docker Compose) to the address people open.'),
    ).toBeInTheDocument()
  })

  it('sends a test email and says where it went', async () => {
    const user = userEvent.setup()
    serve(handlers({
      EmailSettings: () => ({ emailSettings: settings() }),
      SendTestEmail: () => ({ sendTestEmail: { ok: true, sentTo: 'owner@example.com', error: null } }),
    }))
    renderAt('/settings/email')
    await user.click(await screen.findByRole('button', { name: 'Send test email' }))
    expect(await screen.findByText('Sent to owner@example.com')).toBeInTheDocument()
    expect(callsOf('SendTestEmail')).toHaveLength(1)
  })

  it('shows why the test email failed', async () => {
    const user = userEvent.setup()
    serve(handlers({
      EmailSettings: () => ({ emailSettings: settings() }),
      SendTestEmail: () => ({
        sendTestEmail: { ok: false, sentTo: 'owner@example.com', error: 'smtp auth: 535 5.7.8 Authentication failed' },
      }),
    }))
    renderAt('/settings/email')
    await user.click(await screen.findByRole('button', { name: 'Send test email' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('smtp auth: 535 5.7.8 Authentication failed')
    expect(screen.queryByText(/Sent to/)).not.toBeInTheDocument()
  })

  it('shows a refused request', async () => {
    const user = userEvent.setup()
    serve(handlers({
      EmailSettings: () => ({ emailSettings: settings() }),
      SendTestEmail: () => {
        throw new GraphQLRequestError('RATE_LIMITED', 'Too many attempts')
      },
    }))
    renderAt('/settings/email')
    await user.click(await screen.findByRole('button', { name: 'Send test email' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Too many attempts. Try again in a few minutes.')
  })
})

describe('access', () => {
  it('hides the sidebar link and the page for members', async () => {
    serve(handlers({ EmailSettings: () => ({ emailSettings: settings() }) }, member))
    renderAt('/settings/email')
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'API keys' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Email' })).not.toBeInTheDocument()
    expect(callsOf('EmailSettings')).toHaveLength(0)
  })

  it('shows the sidebar link to owners and opens the page', async () => {
    const user = userEvent.setup()
    serve(handlers({ EmailSettings: () => ({ emailSettings: settings() }), ApiKeys: () => ({ apiKeys: [] }) }))
    renderAt('/settings/api-keys')
    await user.click(await screen.findByRole('link', { name: 'Email' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/settings\/email$/))
    expect(await screen.findByText('smtp.example.com')).toBeInTheDocument()
  })
})
