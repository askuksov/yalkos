import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../api/client'
import { QrCode } from '../features/two-factor/QrCode'
import { owner, signedInAs } from '../test/fixtures'
import { refetchAndSettle, renderAt } from '../test/render'
import { callsOf, mocked, serve, type Handler } from '../test/serve'

vi.mock('../api/client', async (orig) => {
  const actual = await orig<typeof import('../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

const setupData = { secret: 'JBSWY3DPEHPK3PXP', otpauthUri: 'otpauth://totp/Yalkos:o%40example.com?secret=JBSWY3DPEHPK3PXP&issuer=Yalkos' }
const codes = Array.from({ length: 10 }, (_, i) => `ABCDE-FGHJ${'ABCDEFGHJK'[i]}`)
const heading = 'Two-factor authentication'
const gatedText = 'Your workspace requires two-factor authentication'

function status(over: Record<string, unknown> = {}) {
  return { available: true, enabled: false, required: false, setupRequired: false, recoveryCodesLeft: 0, ...over }
}
const on = (over: Record<string, unknown> = {}) => status({ enabled: true, recoveryCodesLeft: 10, ...over })

function handlers(st: () => Record<string, unknown>, extra: Record<string, Handler> = {}) {
  return {
    ...signedInAs(owner),
    Viewer: () => ({ viewer: owner, twoFactorStatus: { setupRequired: st().setupRequired === true } }),
    TwoFactorStatus: () => ({ twoFactorStatus: st() }),
    ...extra,
  }
}

const invalid = (field: string) => () => {
  throw new GraphQLRequestError('INVALID_INPUT', 'incorrect', { field, reason: 'mismatch' })
}

/** Fails the first request; the retry answers when the test says so. */
function failsThenWaits(field: string) {
  let resolve!: (value: unknown) => void
  let reject!: (reason: unknown) => void
  const answer = new Promise<unknown>((res, rej) => {
    resolve = res
    reject = rej
  })
  let calls = 0
  const handler: Handler = () => (calls++ === 0 ? invalid(field)() : answer)
  return { handler, resolve, reject }
}

/**
 * Submits again and edits a field at once, before the form has rendered the
 * running request, then goes on editing while it waits.
 */
async function retryAndEdit(submit: string, ...labels: string[]) {
  fireEvent.click(screen.getByRole('button', { name: submit }))
  fireEvent.change(screen.getByLabelText(labels[0]), { target: { value: '1' } })
  for (const label of labels) await userEvent.type(screen.getByLabelText(label), '2')
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: submit })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
}

describe('security settings', () => {
  it('links to the page from the sidebar', async () => {
    serve(handlers(() => status()))
    renderAt('/settings/security')
    expect(await screen.findByRole('link', { name: 'Security' })).toHaveAttribute('href', '/settings/security')
    expect(await screen.findByRole('heading', { name: heading, level: 1 })).toBeInTheDocument()
  })

  it('setup flow shows QR, confirms, shows codes once', async () => {
    let current = status()
    serve(
      handlers(() => current, {
        StartTwoFactorSetup: () => ({ startTwoFactorSetup: setupData }),
        ConfirmTwoFactorSetup: () => {
          current = on()
          return { confirmTwoFactorSetup: codes }
        },
      }),
    )
    const view = renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn on' }))
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByRole('img', { name: 'QR code for your authenticator app' })).toBeInTheDocument()
    expect(screen.getByText('JBSW Y3DP EHPK 3PXP')).toBeInTheDocument()
    expect(callsOf('StartTwoFactorSetup')).toEqual([{ password: 'owner-password' }])
    await userEvent.type(screen.getByLabelText('Code from the app'), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    expect(await screen.findByText(codes[0])).toBeInTheDocument()
    expect(screen.getAllByRole('listitem').filter((li) => codes.includes(li.textContent ?? ''))).toHaveLength(10)
    expect(callsOf('ConfirmTwoFactorSetup')).toEqual([{ code: '123456' }])
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute('download', 'yalkos-recovery-codes.txt')
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute(
      'href',
      `data:text/plain;charset=utf-8,${encodeURIComponent(`${codes.join('\n')}\n`)}`,
    )
    // A refetch that reports it on must not take the codes away.
    await refetchAndSettle(view.client)
    expect(screen.getByText(codes[0])).toBeInTheDocument()
    await userEvent.click(screen.getByRole('checkbox', { name: 'I saved these codes' }))
    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByText(codes[0])).not.toBeInTheDocument()
    expect(await screen.findByText('10 recovery codes left.')).toBeInTheDocument()
    expect(localStorage.length).toBe(0)
    expect(sessionStorage.length).toBe(0)
  })

  it('Done is disabled until saved is checked', async () => {
    serve(handlers(() => on(), { RegenerateRecoveryCodes: () => ({ regenerateRecoveryCodes: codes }) }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Regenerate recovery codes' }))
    await userEvent.type(screen.getByLabelText('Code from the app'), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Regenerate' }))
    const done = await screen.findByRole('button', { name: 'Done' })
    expect(done).toBeDisabled()
    await userEvent.click(screen.getByRole('checkbox', { name: 'I saved these codes' }))
    expect(done).toBeEnabled()
    expect(callsOf('RegenerateRecoveryCodes')).toEqual([{ code: '123456' }])
  })

  it('replaces the authenticator with password and code', async () => {
    serve(handlers(() => on(), { ReplaceAuthenticator: () => ({ replaceAuthenticator: setupData }) }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Replace authenticator' }))
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.type(screen.getByLabelText('Authentication or recovery code'), '654321')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByRole('img', { name: 'QR code for your authenticator app' })).toBeInTheDocument()
    expect(callsOf('ReplaceAuthenticator')).toEqual([{ password: 'owner-password', code: '654321' }])
  })

  it('disables Cancel while the new authenticator is being confirmed', async () => {
    const never = () => new Promise<never>(() => {})
    serve(handlers(() => status(), { StartTwoFactorSetup: () => ({ startTwoFactorSetup: setupData }), ConfirmTwoFactorSetup: never }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn on' }))
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await userEvent.type(await screen.findByLabelText('Code from the app'), '123456')
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled()
    await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled())
  })

  it('disables Cancel while codes are being regenerated', async () => {
    serve(handlers(() => on(), { RegenerateRecoveryCodes: () => new Promise<never>(() => {}) }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Regenerate recovery codes' }))
    await userEvent.type(screen.getByLabelText('Code from the app'), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Regenerate' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled())
  })

  it('keeps a retried setup start pending while its fields are edited', async () => {
    const start = failsThenWaits('password')
    serve(handlers(() => status(), { StartTwoFactorSetup: start.handler }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn on' }))
    await userEvent.type(screen.getByLabelText('Password'), 'nope')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await screen.findByRole('alert')
    await retryAndEdit('Continue', 'Password')
    start.resolve({ startTwoFactorSetup: setupData })
    expect(await screen.findByRole('img', { name: 'QR code for your authenticator app' })).toBeInTheDocument()
    expect(screen.getByText('JBSW Y3DP EHPK 3PXP')).toBeInTheDocument()
  })

  it('keeps a retried confirmation pending while the code is edited', async () => {
    const confirm = failsThenWaits('code')
    serve(handlers(() => status(), { StartTwoFactorSetup: () => ({ startTwoFactorSetup: setupData }), ConfirmTwoFactorSetup: confirm.handler }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn on' }))
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await userEvent.type(await screen.findByLabelText('Code from the app'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await screen.findByRole('alert')
    await retryAndEdit('Confirm', 'Code from the app')
    confirm.resolve({ confirmTwoFactorSetup: codes })
    expect(await screen.findByText(codes[0])).toBeInTheDocument()
  })

  it('keeps a retried regeneration pending while the code is edited', async () => {
    const regenerate = failsThenWaits('code')
    serve(handlers(() => on(), { RegenerateRecoveryCodes: regenerate.handler }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Regenerate recovery codes' }))
    await userEvent.type(screen.getByLabelText('Code from the app'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Regenerate' }))
    await screen.findByRole('alert')
    await retryAndEdit('Regenerate', 'Code from the app')
    regenerate.resolve({ regenerateRecoveryCodes: codes })
    expect(await screen.findByText(codes[0])).toBeInTheDocument()
  })

  it('keeps a retried turn off pending while its fields are edited', async () => {
    let current = on()
    const disable = failsThenWaits('code')
    serve(handlers(() => current, { DisableTwoFactor: disable.handler }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn off' }))
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.type(screen.getByLabelText('Authentication or recovery code'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Turn off two-factor authentication' }))
    await screen.findByRole('alert')
    await retryAndEdit('Turn off two-factor authentication', 'Password', 'Authentication or recovery code')
    current = status()
    disable.resolve({ disableTwoFactor: true })
    expect(await screen.findByRole('button', { name: 'Turn on' })).toBeInTheDocument()
  })

  it('shows the error of a retry whose fields were edited while it ran', async () => {
    const regenerate = failsThenWaits('code')
    serve(handlers(() => on(), { RegenerateRecoveryCodes: regenerate.handler }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Regenerate recovery codes' }))
    await userEvent.type(screen.getByLabelText('Code from the app'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Regenerate' }))
    await screen.findByRole('alert')
    await retryAndEdit('Regenerate', 'Code from the app')
    regenerate.reject(new GraphQLRequestError('INVALID_INPUT', 'incorrect', { field: 'code', reason: 'mismatch' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong code.')
  })

  it('names a wrong password and a wrong code', async () => {
    let wrong = 'password'
    serve(handlers(() => on(), { DisableTwoFactor: () => invalid(wrong)() }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn off' }))
    await userEvent.type(screen.getByLabelText('Password'), 'nope')
    await userEvent.type(screen.getByLabelText('Authentication or recovery code'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Turn off two-factor authentication' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong password.')
    wrong = 'code'
    await userEvent.click(screen.getByRole('button', { name: 'Turn off two-factor authentication' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Wrong code.'))
  })

  it('drops the error once a field changes', async () => {
    serve(handlers(() => on(), { DisableTwoFactor: invalid('code'), RegenerateRecoveryCodes: invalid('code') }))
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn off' }))
    const password = screen.getByLabelText('Password')
    const code = screen.getByLabelText('Authentication or recovery code')
    await userEvent.type(password, 'owner-password')
    await userEvent.type(code, '000000')
    for (const field of [code, password]) {
      await userEvent.click(screen.getByRole('button', { name: 'Turn off two-factor authentication' }))
      expect(await screen.findByRole('alert')).toHaveTextContent('Wrong code.')
      await userEvent.type(field, '1')
      await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
    }
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Regenerate recovery codes' }))
    await userEvent.type(screen.getByLabelText('Code from the app'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Regenerate' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong code.')
    await userEvent.type(screen.getByLabelText('Code from the app'), '1')
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
  })

  it('drops the setup errors once a field changes', async () => {
    let wrongPassword = true
    serve(
      handlers(() => status(), {
        StartTwoFactorSetup: () => (wrongPassword ? invalid('password')() : { startTwoFactorSetup: setupData }),
        ConfirmTwoFactorSetup: invalid('code'),
      }),
    )
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn on' }))
    await userEvent.type(screen.getByLabelText('Password'), 'nope')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong password.')
    await userEvent.type(screen.getByLabelText('Password'), '1')
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
    wrongPassword = false
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await userEvent.type(await screen.findByLabelText('Code from the app'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong code.')
    await userEvent.type(screen.getByLabelText('Code from the app'), '1')
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
  })

  it('turns it off', async () => {
    let current = on()
    serve(
      handlers(() => current, {
        DisableTwoFactor: () => {
          current = status()
          return { disableTwoFactor: true }
        },
      }),
    )
    renderAt('/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn off' }))
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.type(screen.getByLabelText('Authentication or recovery code'), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Turn off two-factor authentication' }))
    expect(await screen.findByRole('button', { name: 'Turn on' })).toBeInTheDocument()
    expect(callsOf('DisableTwoFactor')).toEqual([{ password: 'owner-password', code: '123456' }])
  })

  it('turn off hidden when required', async () => {
    serve(handlers(() => on({ required: true })))
    renderAt('/settings/security')
    expect(await screen.findByRole('button', { name: 'Replace authenticator' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Turn off' })).not.toBeInTheDocument()
    expect(screen.getByText('Your workspace requires two-factor authentication, so it cannot be turned off.')).toBeInTheDocument()
  })

  it('no key shows the explanation', async () => {
    serve(handlers(() => status({ available: false })))
    renderAt('/settings/security')
    expect(await screen.findByText(/This server has no secret key/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'How to set up the secret key' })).toHaveAttribute(
      'href',
      'https://github.com/askuksov/yalkos/blob/main/docs/install.md#secret-key',
    )
    expect(screen.queryByRole('button', { name: 'Turn on' })).not.toBeInTheDocument()
  })

  it('notes few recovery codes after signing in with one', async () => {
    let left = 2
    serve(handlers(() => on({ recoveryCodesLeft: left })))
    const { router, client } = renderAt('/my-issues')
    await screen.findByRole('navigation', { name: 'Main' })
    await router.navigate('/settings/security', { state: { recoveryCodesLeft: 2 } })
    expect(await screen.findByText(/You signed in with a recovery code/)).toHaveTextContent('2 recovery codes left')
    // A new set makes the note pointless.
    left = 10
    await refetchAndSettle(client, { queryKey: ['twoFactorStatus'] })
    expect(screen.queryByText(/You signed in with a recovery code/)).not.toBeInTheDocument()
  })
})

describe('required setup', () => {
  it('redirects to setup on TWO_FACTOR_REQUIRED', async () => {
    serve(handlers(() => status({ required: true, setupRequired: true })))
    renderAt('/my-issues')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/two-factor-setup$/))
    expect(await screen.findByText(gatedText)).toBeInTheDocument()
    expect(screen.queryByRole('navigation', { name: 'Main' })).not.toBeInTheDocument()
    expect(screen.queryByRole('complementary')).not.toBeInTheDocument()
    expect(callsOf('Projects')).toEqual([])
  })

  it('goes to setup when a request starts to be refused', async () => {
    let required = false
    serve(
      handlers(() => status({ required, setupRequired: required }), {
        InboxUnreadCount: () => {
          if (required) throw new GraphQLRequestError('TWO_FACTOR_REQUIRED', 'Set up two-factor authentication')
          return { inboxUnreadCount: 0 }
        },
      }),
    )
    const view = renderAt('/my-issues')
    await screen.findByRole('navigation', { name: 'Main' })
    required = true
    await refetchAndSettle(view.client, { queryKey: ['inboxCount'] })
    expect(await screen.findByText(gatedText)).toBeInTheDocument()
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/two-factor-setup$/)
  })

  it('enters the app after setup', async () => {
    let required = true
    serve(
      handlers(() => status({ required: true, setupRequired: required }), {
        StartTwoFactorSetup: () => ({ startTwoFactorSetup: setupData }),
        ConfirmTwoFactorSetup: () => {
          required = false
          return { confirmTwoFactorSetup: codes }
        },
      }),
    )
    const view = renderAt('/two-factor-setup')
    await userEvent.type(await screen.findByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await userEvent.type(await screen.findByLabelText('Code from the app'), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await screen.findByText(codes[0])
    await refetchAndSettle(view.client)
    expect(screen.getByText(codes[0])).toBeInTheDocument()
    await userEvent.click(screen.getByRole('checkbox', { name: 'I saved these codes' }))
    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/my-issues$/))
    expect(await screen.findByRole('navigation', { name: 'Main' })).toBeInTheDocument()
  })

  it('signs out from the setup page', async () => {
    serve(handlers(() => status({ required: true, setupRequired: true }), { Logout: () => ({ logout: true }) }))
    renderAt('/two-factor-setup')
    await userEvent.click(await screen.findByRole('button', { name: 'Sign out' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/))
  })

  it('leaves the setup page when nothing is required', async () => {
    serve(handlers(() => status()))
    renderAt('/two-factor-setup')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/settings\/security$/))
  })
})

describe('QrCode', () => {
  it('renders an svg without innerHTML', () => {
    const set = vi.spyOn(Element.prototype, 'innerHTML', 'set')
    const { container } = render(<QrCode value={setupData.otpauthUri} />)
    expect(set).not.toHaveBeenCalled()
    set.mockRestore()
    expect(screen.getByRole('img', { name: 'QR code for your authenticator app' }).tagName).toBe('svg')
    expect(container.querySelectorAll('rect').length).toBeGreaterThan(100)
  })
})
