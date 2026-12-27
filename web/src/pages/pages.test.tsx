import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { DocumentNode } from 'graphql'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError, request } from '../api/client'
import { opName, refetchAndSettle, renderAt } from '../test/render'
import { deferred } from '../test/serve'

vi.mock('../api/client', async (orig) => {
  const actual = await orig<typeof import('../api/client')>()
  return { ...actual, request: vi.fn() }
})

const mocked = vi.mocked(request)
type Handler = (vars: Record<string, unknown> | undefined) => unknown

function serve(handlers: Record<string, Handler>) {
  mocked.mockImplementation(async (doc, vars) => {
    const h = handlers[opName(doc as unknown as DocumentNode)]
    if (!h) throw new Error(`unexpected operation ${opName(doc as unknown as DocumentNode)}`)
    return h(vars as Record<string, unknown> | undefined) as never
  })
}

const signedOut = {
  Projects: () => ({ projects: { nodes: [] } }),
  SetupStatus: () => ({ setupStatus: { needed: false, emailEnabled: false } }),
  Viewer: () => {
    throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
  },
}
const owner = { id: 'u1', name: 'Olga', email: 'o@example.com', role: 'OWNER' }
const signedInResult = { user: { id: 'u1' }, twoFactorChallenge: null }
const challenged = { user: null, twoFactorChallenge: 'ch1' }
const wrongCode = () => new GraphQLRequestError('INVALID_INPUT', 'code is incorrect', { field: 'code', reason: 'mismatch' })
// The shell around protected pages loads these.
const shell = {
  Projects: () => ({ projects: { nodes: [] } }),
}

beforeEach(() => {
  mocked.mockReset()
})

describe('LoginPage', () => {
  it('submits and goes home', async () => {
    let loggedIn = false
    serve({
      ...signedOut,
      Viewer: () => {
        if (!loggedIn) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      Login: (vars) => {
        expect(vars).toEqual({ email: 'o@example.com', password: 'owner-password' })
        loggedIn = true
        return { login: signedInResult }
      },
    })
    renderAt('/login')
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/my-issues$/))
    expect(await screen.findByRole('button', { name: /Olga/ })).toBeInTheDocument()
  })

  it('shows invalid credentials message', async () => {
    serve({
      ...signedOut,
      Login: () => {
        throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Invalid email or password')
      },
    })
    renderAt('/login')
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'bad-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Invalid email or password')).toBeInTheDocument()
  })

  it('shows rate limit message', async () => {
    serve({
      ...signedOut,
      Login: () => {
        throw new GraphQLRequestError('RATE_LIMITED', 'whatever')
      },
    })
    renderAt('/login')
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'bad-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Too many attempts. Try again in a few minutes.')).toBeInTheDocument()
  })

  it('links to the forgot password page when email is set up', async () => {
    serve({ ...signedOut, SetupStatus: () => ({ setupStatus: { needed: false, emailEnabled: true } }) })
    renderAt('/login')
    expect(await screen.findByRole('link', { name: 'Forgot password?' })).toHaveAttribute('href', '/forgot-password')
  })

  it('has no forgot password link when email is off', async () => {
    let settled = false
    serve({
      ...signedOut,
      SetupStatus: () => {
        settled = true
        return { setupStatus: { needed: false, emailEnabled: false } }
      },
    })
    renderAt('/login')
    await screen.findByLabelText('Email')
    await waitFor(() => expect(settled).toBe(true))
    await act(async () => {})
    expect(screen.queryByRole('link', { name: 'Forgot password?' })).not.toBeInTheDocument()
  })
})

describe('ForgotPasswordPage', () => {
  it('says a link was sent whether or not the account exists', async () => {
    serve({
      ...signedOut,
      RequestPasswordReset: (vars) => {
        expect(vars).toEqual({ email: 'o@example.com' })
        return { requestPasswordReset: true }
      },
    })
    renderAt('/forgot-password')
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.click(screen.getByRole('button', { name: 'Send reset link' }))
    expect(
      await screen.findByText("If an account exists for this email, we've sent a link. It is valid for 1 hour."),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Send reset link' })).not.toBeInTheDocument()
  })

  it('shows rate limit message', async () => {
    serve({
      ...signedOut,
      RequestPasswordReset: () => {
        throw new GraphQLRequestError('RATE_LIMITED', 'whatever')
      },
    })
    renderAt('/forgot-password')
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.click(screen.getByRole('button', { name: 'Send reset link' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Too many attempts. Try again in a few minutes.')
    expect(screen.queryByText(/If an account exists/)).not.toBeInTheDocument()
  })
})

describe('ResetPasswordPage', () => {
  it('says up front that the link is no longer valid', async () => {
    serve({
      ...signedOut,
      PasswordReset: (vars) => {
        expect(vars).toEqual({ token: 'rst123' })
        return { passwordReset: false }
      },
    })
    renderAt('/reset-password/rst123')
    expect(await screen.findByText('This password reset link is invalid or has expired.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Request a new link' })).toHaveAttribute('href', '/forgot-password')
    expect(screen.queryByLabelText('New password')).not.toBeInTheDocument()
  })

  it('does not send passwords that do not match', async () => {
    serve({ ...signedOut, PasswordReset: () => ({ passwordReset: true }), ResetPassword: () => ({ resetPassword: signedInResult }) })
    renderAt('/reset-password/rst123')
    await userEvent.type(await screen.findByLabelText('New password'), 'new-password')
    await userEvent.type(screen.getByLabelText('Confirm password'), 'other-password')
    await userEvent.click(screen.getByRole('button', { name: 'Set password' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Passwords do not match')
    expect(mocked.mock.calls.filter(([doc]) => opName(doc as unknown as DocumentNode) === 'ResetPassword')).toHaveLength(0)
  })

  it('clears the mismatch message once a password changes', async () => {
    serve({ ...signedOut, PasswordReset: () => ({ passwordReset: true }) })
    renderAt('/reset-password/rst123')
    await userEvent.type(await screen.findByLabelText('New password'), 'new-password')
    await userEvent.type(screen.getByLabelText('Confirm password'), 'other-password')
    await userEvent.click(screen.getByRole('button', { name: 'Set password' }))
    expect(await screen.findByText('Passwords do not match')).toBeInTheDocument()
    await userEvent.type(screen.getByLabelText('Confirm password'), 'x')
    expect(screen.queryByText('Passwords do not match')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Set password' }))
    expect(await screen.findByText('Passwords do not match')).toBeInTheDocument()
    await userEvent.type(screen.getByLabelText('New password'), 'x')
    expect(screen.queryByText('Passwords do not match')).not.toBeInTheDocument()
  })

  it('shows the error of a link that stopped working', async () => {
    serve({
      ...signedOut,
      PasswordReset: () => ({ passwordReset: true }),
      ResetPassword: () => {
        throw new GraphQLRequestError('RESET_LINK_INVALID', 'x')
      },
    })
    renderAt('/reset-password/rst123')
    await userEvent.type(await screen.findByLabelText('New password'), 'new-password')
    await userEvent.type(screen.getByLabelText('Confirm password'), 'new-password')
    await userEvent.click(screen.getByRole('button', { name: 'Set password' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('This password reset link is invalid or has expired.')
  })

  it('sets the password and goes home signed in', async () => {
    let done = false
    let resetReads = 0
    serve({
      ...signedOut,
      Viewer: () => {
        if (!done) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      PasswordReset: () => {
        resetReads++
        return { passwordReset: !done }
      },
      ResetPassword: (vars) => {
        expect(vars).toEqual({ token: 'rst123', password: 'new-password' })
        done = true
        return { resetPassword: signedInResult }
      },
    })
    renderAt('/reset-password/rst123')
    await userEvent.type(await screen.findByLabelText('New password'), 'new-password')
    await userEvent.type(screen.getByLabelText('Confirm password'), 'new-password')
    await userEvent.click(screen.getByRole('button', { name: 'Set password' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/my-issues$/))
    expect(await screen.findByRole('button', { name: /Olga/ })).toBeInTheDocument()
    expect(resetReads).toBe(1)
  })
})

describe('two-factor sign-in', () => {
  // A server that asks for a code and signs in once verify accepts it.
  const serveTwoFactor = (verify: Handler) => {
    let done = false
    serve({
      ...signedOut,
      ...shell,
      Viewer: () => {
        if (!done) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      Login: () => ({ login: challenged }),
      PasswordReset: () => ({ passwordReset: true }),
      ResetPassword: () => ({ resetPassword: challenged }),
      VerifyTwoFactor: (vars) => {
        const result = verify(vars)
        done = true
        return { verifyTwoFactor: result }
      },
    })
  }
  const verified = (recoveryCodesLeft: number | null = null) => ({ user: { id: 'u1' }, recoveryCodesLeft })
  const signIn = async () => {
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  }
  const sendCode = async (label: string, code: string) => {
    await userEvent.type(await screen.findByLabelText(label), code)
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
  }
  const resetPassword = async () => {
    await userEvent.type(await screen.findByLabelText('New password'), 'new-password')
    await userEvent.type(screen.getByLabelText('Confirm password'), 'new-password')
    await userEvent.click(screen.getByRole('button', { name: 'Set password' }))
  }

  it('login with 2FA shows the code step and signs in', async () => {
    serveTwoFactor((vars) => {
      expect(vars).toEqual({ challenge: 'ch1', code: '123456' })
      return verified()
    })
    renderAt('/login')
    await signIn()
    const input = await screen.findByLabelText('Authentication code')
    expect(input).toHaveAttribute('autocomplete', 'one-time-code')
    expect(input).toHaveAttribute('inputmode', 'numeric')
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/)
    await sendCode('Authentication code', '123456')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/my-issues$/))
    expect(await screen.findByRole('button', { name: /Olga/ })).toBeInTheDocument()
  })

  it('wrong code shows the error and keeps the step', async () => {
    serveTwoFactor(() => {
      throw wrongCode()
    })
    renderAt('/login')
    await signIn()
    await sendCode('Authentication code', '000000')
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong code. Try again.')
    expect(screen.getByLabelText('Authentication code')).toBeInTheDocument()
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/)
  })

  it('expired challenge returns to the password form', async () => {
    serveTwoFactor(() => {
      throw new GraphQLRequestError('SIGN_IN_EXPIRED', 'x')
    })
    renderAt('/login')
    await signIn()
    await sendCode('Authentication code', '123456')
    expect(await screen.findByRole('alert')).toHaveTextContent('This sign-in has expired. Sign in again.')
    expect(screen.queryByLabelText('Authentication code')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Start again' }))
    expect(screen.getByLabelText('Password')).toHaveValue('')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it.each([
    [3, '/settings/security', { recoveryCodesLeft: 3 }],
    [4, '/my-issues', null],
  ])('with %i recovery codes left goes to %s', async (left, path, state) => {
    serveTwoFactor((vars) => {
      expect(vars).toEqual({ challenge: 'ch1', code: 'ABCDE-FGHJK' })
      return verified(left)
    })
    const { router } = renderAt('/login')
    await signIn()
    await userEvent.click(await screen.findByRole('button', { name: 'Use a recovery code' }))
    expect(screen.getByLabelText('Recovery code')).toHaveAttribute('inputmode', 'text')
    await sendCode('Recovery code', 'ABCDE-FGHJK')
    await waitFor(() => expect(router.state.location.pathname).toBe(path))
    expect(router.state.location.state).toEqual(state)
  })

  it('reset password with 2FA asks for the code', async () => {
    serveTwoFactor(() => verified())
    renderAt('/reset-password/rst123')
    await resetPassword()
    await sendCode('Authentication code', '123456')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/my-issues$/))
  })

  it('keeps the code step when the used reset link is read again', async () => {
    let used = false
    serve({
      ...signedOut,
      PasswordReset: () => ({ passwordReset: !used }),
      ResetPassword: () => {
        used = true
        return { resetPassword: challenged }
      },
    })
    const { client } = renderAt('/reset-password/rst123')
    await resetPassword()
    await screen.findByLabelText('Authentication code')
    await refetchAndSettle(client, { queryKey: ['passwordReset'] })
    expect(screen.getByLabelText('Authentication code')).toBeInTheDocument()
  })

  it('starts again at sign-in when the challenge of a reset expired', async () => {
    serveTwoFactor(() => {
      throw new GraphQLRequestError('SIGN_IN_EXPIRED', 'x')
    })
    renderAt('/reset-password/rst123')
    await resetPassword()
    await sendCode('Authentication code', '123456')
    await userEvent.click(await screen.findByRole('button', { name: 'Start again' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/))
    expect(await screen.findByLabelText('Password')).toBeInTheDocument()
  })
})

describe('SetupPage', () => {
  it('prefills code from query string', async () => {
    serve({ SetupStatus: () => ({ setupStatus: { needed: true } }) })
    renderAt('/setup?code=ABCD2345')
    expect(await screen.findByLabelText('Setup code')).toHaveValue('ABCD2345')
  })
})

describe('RequireAuth', () => {
  it('redirects to /setup when needed', async () => {
    serve({ SetupStatus: () => ({ setupStatus: { needed: true } }) })
    renderAt('/')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/setup'))
  })

  it('redirects to /login when unauthenticated', async () => {
    serve(signedOut)
    renderAt('/settings/api-keys')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/login'))
  })

  describe('failed refetch with data cached', () => {
    const open = async () => {
      let fail: GraphQLRequestError | null = null
      const answer = <T,>(data: T) => () => {
        if (fail) throw fail
        return data
      }
      serve({
        ...shell,
        SetupStatus: answer({ setupStatus: { needed: false } }),
        Viewer: answer({ viewer: owner }),
        ApiKeys: () => ({ apiKeys: [] }),
      })
      const view = renderAt('/settings/api-keys')
      await screen.findByText('No API keys yet.')
      const refetch = async (err: GraphQLRequestError) => {
        fail = err
        await refetchAndSettle(view.client, { queryKey: ['viewer'] })
        await refetchAndSettle(view.client, { queryKey: ['setupStatus'] })
      }
      return { refetch }
    }

    it('keeps the app on a network error', async () => {
      const { refetch } = await open()
      await refetch(new GraphQLRequestError('NETWORK_ERROR', 'offline'))
      expect(screen.getByText('No API keys yet.')).toBeInTheDocument()
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    })

    it('still redirects to /login on an authentication error', async () => {
      const { refetch } = await open()
      await refetch(new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required'))
      await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/login'))
    })
  })
})

describe('ApiKeysPage', () => {
  it('shows a new key once', async () => {
    const plain = 'yal_api_' + 'a'.repeat(40)
    serve({
      ...shell,
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      Viewer: () => ({ viewer: owner }),
      ApiKeys: () => ({
        apiKeys: [{ id: 'k1', name: 'CI', displayPrefix: 'yal_api_aaaa…', createdAt: '2026-10-30T09:05:00Z', lastUsedAt: null }],
      }),
      CreateApiKey: (vars) => {
        expect(vars).toEqual({ name: 'CI' })
        return { createApiKey: { key: plain, apiKey: { id: 'k1' } } }
      },
    })
    renderAt('/settings/api-keys')
    await userEvent.type(await screen.findByLabelText('Key name'), 'CI')
    await userEvent.click(screen.getByRole('button', { name: 'Create key' }))
    expect(await screen.findByText(plain)).toBeInTheDocument()
    expect(screen.getByText(/You will not see this key again/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByText(plain)).not.toBeInTheDocument()
    expect(screen.getByText('yal_api_aaaa…')).toBeInTheDocument()
  })

  const keysPage = (create?: Handler) => ({
    ...shell,
    SetupStatus: () => ({ setupStatus: { needed: false } }),
    Viewer: () => ({ viewer: owner }),
    ApiKeys: () => ({ apiKeys: [] }),
    ...(create ? { CreateApiKey: create } : {}),
  })
  const claudeCommand = (key: string) =>
    `claude mcp add --transport http yalkos ${window.location.origin}/mcp --header "Authorization: Bearer ${key}"`
  const count = (text: string) => (document.body.textContent ?? '').split(text).length - 1

  it('says there are no keys yet', async () => {
    serve(keysPage())
    renderAt('/settings/api-keys')
    expect(await screen.findByText('No API keys yet.')).toBeInTheDocument()
  })

  describe('revoking a key', () => {
    const calls: Array<Record<string, unknown> | undefined> = []
    const withKey = (revoke: Handler) => {
      calls.length = 0
      serve({
        ...keysPage(),
        ApiKeys: () => ({
          apiKeys: [{ id: 'k1', name: 'CI', displayPrefix: 'yal_api_aaaa…', createdAt: '2026-10-30T09:05:00Z', lastUsedAt: null }],
        }),
        RevokeApiKey: (vars) => {
          calls.push(vars)
          return revoke(vars)
        },
      })
      renderAt('/settings/api-keys')
    }
    const openDialog = async () => {
      await userEvent.click(await screen.findByRole('button', { name: 'Revoke CI' }))
      return screen.getByRole('dialog')
    }

    it('asks before revoking a key', async () => {
      withKey(() => ({ revokeApiKey: true }))
      const dialog = await openDialog()
      expect(within(dialog).getByRole('heading', { name: 'Revoke “CI”?' })).toBeInTheDocument()
      expect(within(dialog).getByText('Agents and scripts using this key stop working right away.')).toBeInTheDocument()
      expect(calls).toHaveLength(0)
    })

    it('does not revoke on Cancel', async () => {
      withKey(() => ({ revokeApiKey: true }))
      const dialog = await openDialog()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(calls).toHaveLength(0)
    })

    it('revokes after confirming', async () => {
      withKey(() => ({ revokeApiKey: true }))
      const dialog = await openDialog()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(calls).toEqual([{ id: 'k1' }])
    })

    it('sends one request on a double click', async () => {
      const held = deferred<{ revokeApiKey: boolean }>()
      withKey(() => held.promise)
      const dialog = await openDialog()
      await userEvent.dblClick(within(dialog).getByRole('button', { name: 'Revoke' }))
      held.resolve({ revokeApiKey: true })
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(calls).toHaveLength(1)
    })

    // Two keys; CI's revoke is in flight, its dialog was cancelled and Laptop's is open.
    const openLaptopWhileRevokingCI = async (revoke: Handler) => {
      serve({
        ...keysPage(),
        ApiKeys: () => ({
          apiKeys: [
            { id: 'k1', name: 'CI', displayPrefix: 'yal_api_aaaa…', createdAt: '2026-10-30T09:05:00Z', lastUsedAt: null },
            { id: 'k2', name: 'Laptop', displayPrefix: 'yal_api_bbbb…', createdAt: '2026-10-30T09:06:00Z', lastUsedAt: null },
          ],
        }),
        RevokeApiKey: revoke,
      })
      const { client } = renderAt('/settings/api-keys')
      await userEvent.click(await screen.findByRole('button', { name: 'Revoke CI' }))
      await userEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Revoke' }))
      await userEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      await userEvent.click(screen.getByRole('button', { name: 'Revoke Laptop' }))
      expectLaptopDialog()
      return client
    }
    const expectLaptopDialog = () =>
      expect(within(screen.getByRole('dialog')).getByRole('heading', { name: 'Revoke “Laptop”?' })).toBeInTheDocument()
    const confirmButton = () => within(screen.getByRole('dialog')).getByRole('button', { name: 'Revoke' })

    it('keeps a newer confirmation open when an earlier revoke finishes', async () => {
      const held = deferred<{ revokeApiKey: boolean }>()
      const client = await openLaptopWhileRevokingCI(() => held.promise)
      expect(confirmButton()).toBeDisabled()
      held.resolve({ revokeApiKey: true })
      await waitFor(() => expect(client.isMutating()).toBe(0))
      expectLaptopDialog()
      await waitFor(() => expect(confirmButton()).toBeEnabled())
    })

    it('keeps a newer confirmation open when an earlier revoke fails, and the error after the newer one', async () => {
      const held = deferred<{ revokeApiKey: boolean }>()
      const client = await openLaptopWhileRevokingCI((v) => (v?.id === 'k1' ? held.promise : { revokeApiKey: true }))
      held.reject(new GraphQLRequestError('INVALID_INPUT', 'Key is in use'))
      await waitFor(() => expect(client.isMutating()).toBe(0))
      expectLaptopDialog()
      await waitFor(() => expect(confirmButton()).toBeEnabled())
      await userEvent.click(confirmButton())
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(screen.getByRole('alert')).toHaveTextContent('Could not revoke “CI”: Key is in use')
    })

    it('drops the error of a key when its revoke is tried again', async () => {
      let fail = true
      withKey(() => {
        if (fail) throw new GraphQLRequestError('INVALID_INPUT', 'Key is in use')
        return { revokeApiKey: true }
      })
      await openDialog()
      await userEvent.click(confirmButton())
      expect(await screen.findByRole('alert')).toBeInTheDocument()
      fail = false
      await openDialog()
      await userEvent.click(confirmButton())
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    })

    // The revoked row is gone by the time the dialog closes.
    const withRevocableKey = () => {
      let revoked = false
      serve({
        ...keysPage(),
        ApiKeys: () => ({
          apiKeys: revoked ? [] : [{ id: 'k1', name: 'CI', displayPrefix: 'yal_api_aaaa…', createdAt: '2026-10-30T09:05:00Z', lastUsedAt: null }],
        }),
        CreateApiKey: () => ({ createApiKey: { key: 'yal_api_secret', apiKey: { id: 'k2' } } }),
        RevokeApiKey: () => {
          revoked = true
          return { revokeApiKey: true }
        },
      })
      renderAt('/settings/api-keys')
    }

    it('moves focus to the key name after a revoke', async () => {
      withRevocableKey()
      await openDialog()
      await userEvent.click(confirmButton())
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(screen.getByLabelText('Key name')).toHaveFocus()
    })

    it('moves focus to Copy after a revoke while a new key is shown', async () => {
      withRevocableKey()
      await userEvent.type(await screen.findByLabelText('Key name'), 'New')
      await userEvent.click(screen.getByRole('button', { name: 'Create key' }))
      const copyKey = await screen.findByRole('button', { name: 'Copy new API key' })
      await openDialog()
      await userEvent.click(confirmButton())
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(copyKey).toHaveFocus()
    })

    it('returns focus to the row button on Cancel and names the actions column', async () => {
      withRevocableKey()
      const dialog = await openDialog()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(screen.getByRole('button', { name: 'Revoke CI' })).toHaveFocus()
      expect(screen.getByRole('columnheader', { name: 'Actions' })).toBeInTheDocument()
    })

    it('closes the dialog and shows the error when revoking fails', async () => {
      withKey(() => {
        throw new GraphQLRequestError('INVALID_INPUT', 'Key not found')
      })
      const dialog = await openDialog()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(screen.getByRole('alert')).toHaveTextContent('Key not found')
    })
  })

  it('shows agent setup with a placeholder key', async () => {
    serve(keysPage())
    renderAt('/settings/api-keys')
    expect(await screen.findByRole('heading', { name: 'Connect an AI agent' })).toBeInTheDocument()
    expect(screen.getByText(claudeCommand('YOUR_API_KEY'))).toBeInTheDocument()
    expect(document.body.textContent).toContain(`${window.location.origin}/mcp`)
    expect(screen.getByText('Anyone with the key can act as you. Revoke it here if it leaks.')).toBeInTheDocument()
    expect(document.body.textContent).toContain('Authorization: Bearer <key>')
  })

  it('puts a just-created key into the agent commands', async () => {
    const plain = 'yal_api_' + 'b'.repeat(40)
    serve(keysPage(() => ({ createApiKey: { key: plain, apiKey: { id: 'k2' } } })))
    renderAt('/settings/api-keys')
    await userEvent.type(await screen.findByLabelText('Key name'), 'Agent')
    await userEvent.click(screen.getByRole('button', { name: 'Create key' }))
    expect(await screen.findByText(claudeCommand(plain))).toBeInTheDocument()
    expect(screen.getByText(`export YALKOS_API_KEY=${plain}`)).toBeInTheDocument()
    // The OpenCode config names the variable, so the file can be committed safely.
    expect(document.body.textContent).toContain('"Authorization": "Bearer {env:YALKOS_API_KEY}"')
    expect(count(plain)).toBe(3)
    expect(count('YOUR_API_KEY')).toBe(0)
    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(count(plain)).toBe(0)
    expect(count('YOUR_API_KEY')).toBe(2)
  })

  it('copies the OpenCode config', async () => {
    const user = userEvent.setup()
    serve(keysPage())
    renderAt('/settings/api-keys')
    await screen.findByRole('heading', { name: 'Connect an AI agent' })
    const copies = [
      screen.getByRole('button', { name: 'Copy Claude Code command' }),
      screen.getByRole('button', { name: 'Copy OpenCode configuration' }),
      screen.getByRole('button', { name: 'Copy environment variable export' }),
    ]
    expect(screen.getAllByRole('button', { name: /^Copy/ })).toHaveLength(3)
    await user.click(copies[1])
    const cfg = JSON.parse(await navigator.clipboard.readText())
    expect(cfg.mcp.yalkos).toEqual({
      type: 'remote',
      url: `${window.location.origin}/mcp`,
      headers: { Authorization: 'Bearer {env:YALKOS_API_KEY}' },
      oauth: false,
    })
    await user.click(copies[2])
    expect(await navigator.clipboard.readText()).toBe('export YALKOS_API_KEY=YOUR_API_KEY')
    await user.click(copies[0])
    expect(await navigator.clipboard.readText()).toBe(claudeCommand('YOUR_API_KEY'))
  })
})

describe('SessionWatcher', () => {
  const signedIn = {
    ...shell,
    SetupStatus: () => ({ setupStatus: { needed: false } }),
    Viewer: () => ({ viewer: owner }),
  }
  const lost = () => {
    throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
  }

  it('redirects to /login when a query on a protected page loses the session', async () => {
    serve({ ...signedIn, ApiKeys: lost })
    renderAt('/settings/api-keys')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/login'))
  })

  it('keeps the query string in the return address when a query loses the session', async () => {
    serve({ ...signedIn, ApiKeys: lost })
    const { router } = renderAt('/settings/api-keys?tab=keys&x=1')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/))
    expect(router.state.location.state).toEqual({ from: '/settings/api-keys?tab=keys&x=1' })
  })

  it('returns to the original URL with its query string after signing in again', async () => {
    let alive = true
    let lose = true
    serve({
      ...shell,
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      Viewer: () => {
        if (!alive) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      ApiKeys: () => {
        if (lose) {
          lose = false
          alive = false
          return lost()
        }
        return { apiKeys: [] }
      },
      Login: () => {
        alive = true
        return { login: signedInResult }
      },
    })
    const { router } = renderAt('/settings/api-keys?tab=keys&x=1')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/))
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/settings/api-keys'))
    expect(router.state.location.search).toBe('?tab=keys&x=1')
  })

  it('redirects to /login when a mutation loses the session', async () => {
    serve({ ...signedIn, ApiKeys: () => ({ apiKeys: [] }), CreateApiKey: lost })
    renderAt('/settings/api-keys')
    await userEvent.type(await screen.findByLabelText('Key name'), 'CI')
    expect(screen.getByTestId('where')).toHaveTextContent('/settings/api-keys')
    await userEvent.click(screen.getByRole('button', { name: 'Create key' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/login'))
  })

  it('ignores an auth error from a mutation of the previous session', async () => {
    const held = deferred<never>()
    let loggedIn = true
    serve({
      ...shell,
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      Viewer: () => {
        if (!loggedIn) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      ApiKeys: () => ({
        apiKeys: [{ id: 'k1', name: 'CI', displayPrefix: 'yal_api_aaaa…', createdAt: '2026-10-30T09:05:00Z', lastUsedAt: null }],
      }),
      // Started under the old session; its answer arrives after the new sign-in.
      CreateApiKey: () => held.promise,
      RevokeApiKey: () => {
        loggedIn = false
        return lost()
      },
      Login: () => {
        loggedIn = true
        return { login: signedInResult }
      },
    })
    const { client } = renderAt('/settings/api-keys')
    await userEvent.type(await screen.findByLabelText('Key name'), 'CI')
    await userEvent.click(screen.getByRole('button', { name: 'Create key' }))
    await userEvent.click(screen.getByRole('button', { name: 'Revoke CI' }))
    await userEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/))

    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/settings\/api-keys$/))
    expect(await screen.findByText('yal_api_aaaa…')).toBeInTheDocument()

    held.reject(new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required'))
    await new Promise((r) => setTimeout(r, 50))
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/settings\/api-keys$/)
    expect(client.getQueryData(['viewer'])).toBeDefined()
    expect(screen.getByText('yal_api_aaaa…')).toBeInTheDocument()
  })

  it('still redirects on an auth error from a mutation of the current session after a new sign-in', async () => {
    let loggedIn = false
    serve({
      ...shell,
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      Viewer: () => {
        if (!loggedIn) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      ApiKeys: () => ({ apiKeys: [] }),
      CreateApiKey: lost,
      Login: () => {
        loggedIn = true
        return { login: signedInResult }
      },
    })
    renderAt('/settings/api-keys')
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await userEvent.type(await screen.findByLabelText('Key name'), 'CI')
    await userEvent.click(screen.getByRole('button', { name: 'Create key' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/))
  })

  it('stays on /login after a wrong password', async () => {
    serve({
      ...signedOut,
      Login: () => {
        throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Invalid email or password')
      },
    })
    renderAt('/login')
    await userEvent.type(await screen.findByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'bad-password')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Invalid email or password')).toBeInTheDocument()
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/login$/)
  })
})

describe('InvitePage', () => {
  const details = { email: 'mia@example.com', role: 'MEMBER', expiresAt: '2026-12-15T10:00:00Z' }

  it('prefills the invited email and lets it change', async () => {
    let accepted: unknown
    serve({
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      InviteByToken: (vars) => {
        expect(vars).toEqual({ token: 'tok123' })
        return { invite: details }
      },
      AcceptInvite: (vars) => {
        accepted = vars
        throw new GraphQLRequestError('INVITE_INVALID', 'x')
      },
    })
    renderAt('/invite/tok123')
    const email = await screen.findByLabelText('Email')
    await waitFor(() => expect(email).toHaveValue('mia@example.com'))
    await userEvent.clear(email)
    await userEvent.type(email, 'mia@work.example')
    await userEvent.type(screen.getByLabelText('Name'), 'Mia')
    await userEvent.type(screen.getByLabelText('Password'), 'mia-password')
    await userEvent.click(screen.getByRole('button', { name: 'Join workspace' }))
    await screen.findByRole('alert')
    expect(accepted).toEqual({ input: { token: 'tok123', name: 'Mia', email: 'mia@work.example', password: 'mia-password' } })
  })

  it('goes home after joining without reloading the used invite', async () => {
    let joined = false
    let inviteReads = 0
    serve({
      ...shell,
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      Viewer: () => {
        if (!joined) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      InviteByToken: () => {
        inviteReads++
        return { invite: joined ? null : details }
      },
      AcceptInvite: () => {
        joined = true
        return { acceptInvite: { id: 'u2' } }
      },
    })
    renderAt('/invite/tok123')
    await waitFor(() => expect(screen.getByLabelText('Email')).toHaveValue('mia@example.com'))
    await userEvent.type(screen.getByLabelText('Name'), 'Mia')
    await userEvent.type(screen.getByLabelText('Password'), 'mia-password')
    await userEvent.click(screen.getByRole('button', { name: 'Join workspace' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/my-issues$/))
    expect(inviteReads).toBe(1)
  })

  it('says up front that the link is no longer valid', async () => {
    serve({
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      InviteByToken: () => ({ invite: null }),
    })
    renderAt('/invite/tok123')
    expect(await screen.findByText('This invite link is invalid or has expired.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Join workspace' })).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Email')).not.toBeInTheDocument()
  })

  it('shows invalid link message', async () => {
    serve({
      SetupStatus: () => ({ setupStatus: { needed: false } }),
      InviteByToken: () => ({ invite: { ...details, email: null } }),
      AcceptInvite: () => {
        throw new GraphQLRequestError('INVITE_INVALID', 'x')
      },
    })
    renderAt('/invite/tok123')
    await userEvent.type(await screen.findByLabelText('Name'), 'Mia')
    await userEvent.type(screen.getByLabelText('Email'), 'mia@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'mia-password')
    await userEvent.click(screen.getByRole('button', { name: 'Join workspace' }))
    expect(await screen.findByText('This invite link is invalid or has expired.')).toBeInTheDocument()
  })
})

describe('setup flow', () => {
  it('lands on home after setup instead of bouncing back to /setup', async () => {
    let done = false
    serve({
      ...shell,
      SetupStatus: () => ({ setupStatus: { needed: !done } }),
      Viewer: () => {
        if (!done) throw new GraphQLRequestError('AUTHENTICATION_ERROR', 'Authentication required')
        return { viewer: owner }
      },
      Setup: () => {
        done = true
        return { setup: { id: 'u1' } }
      },
    })
    renderAt('/')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/setup'))
    await userEvent.type(screen.getByLabelText('Setup code'), 'ABCD2345')
    await userEvent.type(screen.getByLabelText('Workspace name'), 'Acme')
    await userEvent.type(screen.getByLabelText('Your name'), 'Olga')
    await userEvent.type(screen.getByLabelText('Email'), 'o@example.com')
    await userEvent.type(screen.getByLabelText('Password'), 'owner-password')
    await userEvent.click(screen.getByRole('button', { name: 'Create workspace' }))
    expect(await screen.findByRole('button', { name: /Olga/ })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/my-issues$/))
  })
})

describe('client', () => {
  it('turns a non-GraphQL error body into a readable error', async () => {
    const { request: realRequest } = await vi.importActual<typeof import('../api/client')>('../api/client')
    const { ViewerQuery } = await import('../api/operations')
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"error":"request origin does not match BASE_URL"}', { status: 403 })))
    await expect(realRequest(ViewerQuery)).rejects.toMatchObject({ message: 'request origin does not match BASE_URL' })
    vi.unstubAllGlobals()
  })
})
