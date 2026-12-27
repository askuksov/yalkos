import { useMutation } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'

import { errorMessage, request } from '../api/client'
import { useEmailEnabled } from '../api/hooks'
import { LoginMutation } from '../api/operations'
import { TwoFactorStep } from '../auth/TwoFactorStep'
import { useSignedIn } from '../auth/useSignedIn'
import { Button } from '../ui/Button'
import { Layout } from './Layout'

export function LoginPage() {
  const { t } = useTranslation('auth')
  const signedIn = useSignedIn()
  const emailEnabled = useEmailEnabled()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [challenge, setChallenge] = useState<string | null>(null)
  const login = useMutation({
    mutationFn: () => request(LoginMutation, { email, password }),
    onSuccess: async ({ login: result }) => {
      if (result.twoFactorChallenge) {
        setPassword('')
        setChallenge(result.twoFactorChallenge)
        return
      }
      await signedIn()
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    login.mutate()
  }
  if (challenge) {
    return (
      <Layout title={t('login.title')}>
        <TwoFactorStep challenge={challenge} onSignedIn={signedIn} onStartAgain={() => setChallenge(null)} />
      </Layout>
    )
  }
  return (
    <Layout title={t('login.title')}>
      <form onSubmit={submit}>
        <label>
          {t('login.email')}
          <input type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} required />
        </label>
        <label>
          {t('login.password')}
          <input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </label>
        {login.error && <p role="alert">{errorMessage(login.error)}</p>}
        <Button type="submit" variant="primary" disabled={login.isPending}>
          {t('login.submit')}
        </Button>
      </form>
      {emailEnabled && (
        <p>
          <Link to="/forgot-password">{t('login.forgot')}</Link>
        </p>
      )}
    </Layout>
  )
}
