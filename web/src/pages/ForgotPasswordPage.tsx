import { useMutation } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'

import { errorMessage, request } from '../api/client'
import { RequestPasswordResetMutation } from '../api/operations'
import { Button } from '../ui/Button'
import { Layout } from './Layout'

/** Asks for a password reset link. The answer is the same whether or not the account exists. */
export function ForgotPasswordPage() {
  const { t } = useTranslation('auth')
  const [email, setEmail] = useState('')
  const send = useMutation({ mutationFn: () => request(RequestPasswordResetMutation, { email }) })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    send.mutate()
  }
  return (
    <Layout title={t('forgot.title')}>
      {send.isSuccess ? (
        <p role="status">{t('forgot.sent')}</p>
      ) : (
        <>
          <p>{t('forgot.hint')}</p>
          <form onSubmit={submit}>
            <label>
              {t('forgot.email')}
              <input type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} required />
            </label>
            {send.error && <p role="alert">{errorMessage(send.error)}</p>}
            <Button type="submit" variant="primary" disabled={send.isPending}>
              {t('forgot.submit')}
            </Button>
          </form>
        </>
      )}
      <p>
        <Link to="/login">{t('forgot.back')}</Link>
      </p>
    </Layout>
  )
}
