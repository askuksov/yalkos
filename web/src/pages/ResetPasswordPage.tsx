import { useMutation, useQuery } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useNavigate, useParams } from 'react-router'

import { errorMessage, request } from '../api/client'
import { PasswordResetQuery, ResetPasswordMutation } from '../api/operations'
import { TwoFactorStep } from '../auth/TwoFactorStep'
import { useSignedIn } from '../auth/useSignedIn'
import { Button } from '../ui/Button'
import { Layout } from './Layout'

/** Sets a new password with a reset link and signs in. */
export function ResetPasswordPage() {
  const { t } = useTranslation('auth')
  const { token = '' } = useParams()
  const navigate = useNavigate()
  const signedIn = useSignedIn()
  // Set once the password is changed and a code is still to be entered. The
  // link is used by then, so its state no longer decides what the page shows.
  const [challenge, setChallenge] = useState<string | null>(null)
  const valid = useQuery({
    queryKey: ['passwordReset', token],
    queryFn: () => request(PasswordResetQuery, { token }),
    retry: false,
  })
  return (
    <Layout title={t('reset.title')}>
      {challenge ? (
        <TwoFactorStep
          challenge={challenge}
          onSignedIn={signedIn}
          onStartAgain={() => navigate('/login', { replace: true })}
        />
      ) : valid.isPending ? null : valid.data && !valid.data.passwordReset ? (
        <>
          <p role="alert">{t('reset.invalid')}</p>
          <p>
            <Link to="/forgot-password">{t('reset.again')}</Link>
          </p>
        </>
      ) : (
        <>
          {valid.error && <p role="alert">{errorMessage(valid.error)}</p>}
          <ResetForm token={token} onChallenge={setChallenge} />
        </>
      )}
    </Layout>
  )
}

function ResetForm({ token, onChallenge }: { token: string; onChallenge: (challenge: string) => void }) {
  const { t } = useTranslation('auth')
  const signedIn = useSignedIn()
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [mismatch, setMismatch] = useState(false)
  // Typing in either field hides the mismatch message until the next submit.
  const edit = (set: (v: string) => void) => (e: { target: { value: string } }) => {
    set(e.target.value)
    setMismatch(false)
  }
  const reset = useMutation({
    mutationFn: () => request(ResetPasswordMutation, { token, password }),
    onSuccess: async ({ resetPassword: result }) => {
      if (result.twoFactorChallenge) {
        onChallenge(result.twoFactorChallenge)
        return
      }
      await signedIn()
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (password !== confirm) {
      setMismatch(true)
      return
    }
    setMismatch(false)
    reset.mutate()
  }
  return (
    <form onSubmit={submit}>
      <label>
        {t('reset.password')}
        <input type="password" autoComplete="new-password" value={password} onChange={edit(setPassword)} required minLength={8} />
      </label>
      <label>
        {t('reset.confirm')}
        <input type="password" autoComplete="new-password" value={confirm} onChange={edit(setConfirm)} required minLength={8} />
      </label>
      {mismatch ? (
        <p role="alert">{t('reset.mismatch')}</p>
      ) : (
        reset.error && <p role="alert">{errorMessage(reset.error)}</p>
      )}
      <Button type="submit" variant="primary" disabled={reset.isPending}>
        {t('reset.submit')}
      </Button>
    </form>
  )
}
