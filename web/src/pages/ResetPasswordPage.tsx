import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useNavigate, useParams } from 'react-router'

import { errorMessage, request } from '../api/client'
import { PasswordResetQuery, ResetPasswordMutation } from '../api/operations'
import { startSession } from '../auth/session'
import { Button } from '../ui/Button'
import { Layout } from './Layout'

/** Sets a new password with a reset link and signs in. */
export function ResetPasswordPage() {
  const { t } = useTranslation('auth')
  const { token = '' } = useParams()
  const valid = useQuery({
    queryKey: ['passwordReset', token],
    queryFn: () => request(PasswordResetQuery, { token }),
    retry: false,
  })
  return (
    <Layout title={t('reset.title')}>
      {valid.isPending ? null : valid.data && !valid.data.passwordReset ? (
        <>
          <p role="alert">{t('reset.invalid')}</p>
          <p>
            <Link to="/forgot-password">{t('reset.again')}</Link>
          </p>
        </>
      ) : (
        <>
          {valid.error && <p role="alert">{errorMessage(valid.error)}</p>}
          <ResetForm token={token} />
        </>
      )}
    </Layout>
  )
}

function ResetForm({ token }: { token: string }) {
  const { t } = useTranslation('auth')
  const navigate = useNavigate()
  const qc = useQueryClient()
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
    onSuccess: async () => {
      startSession()
      // Reset (not just invalidate): RequireAuth is unmounted here, so stale
      // setupStatus/viewer entries would redirect back on the first render.
      // The link itself is left alone: read again, the used link would
      // replace the form with the invalid-link message before leaving.
      await qc.resetQueries({ predicate: (q) => q.queryKey[0] !== 'passwordReset' })
      navigate('/', { replace: true })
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
