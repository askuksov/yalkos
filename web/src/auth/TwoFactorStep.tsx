import { useMutation } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorMessage, GraphQLRequestError, request } from '../api/client'
import { VerifyTwoFactorMutation } from '../api/operations'
import { Button } from '../ui/Button'

type Props = {
  challenge: string
  onSignedIn: (recoveryCodesLeft: number | null) => void | Promise<void>
  /** Leaves an expired sign-in for the password form. */
  onStartAgain: () => void
}

/** Second step of a sign-in: a code of the authenticator or a recovery code. */
export function TwoFactorStep({ challenge, onSignedIn, onStartAgain }: Props) {
  const { t } = useTranslation('auth')
  const [recovery, setRecovery] = useState(false)
  const [code, setCode] = useState('')
  const verify = useMutation({
    mutationFn: () => request(VerifyTwoFactorMutation, { challenge, code }),
    onSuccess: (data) => onSignedIn(data.verifyTwoFactor.recoveryCodesLeft ?? null),
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    verify.mutate()
  }
  const useRecovery = () => {
    setRecovery(true)
    setCode('')
    verify.reset()
  }
  const error = verify.error instanceof GraphQLRequestError ? verify.error : null
  if (error?.code === 'SIGN_IN_EXPIRED') {
    return (
      <>
        <p role="alert">{errorMessage(error)}</p>
        <Button variant="primary" onClick={onStartAgain}>
          {t('twoFactor.startAgain')}
        </Button>
      </>
    )
  }
  return (
    <form onSubmit={submit}>
      <p>{t(recovery ? 'twoFactor.recoveryHint' : 'twoFactor.hint')}</p>
      <label>
        {t(recovery ? 'twoFactor.recoveryCode' : 'twoFactor.code')}
        {/* The key makes a new input, so the focus moves to it on the switch. */}
        <input
          key={recovery ? 'recovery' : 'code'}
          autoComplete="one-time-code"
          inputMode={recovery ? 'text' : 'numeric'}
          value={code}
          onChange={(e) => setCode(e.target.value)}
          autoFocus
          required
        />
      </label>
      {verify.error && (
        <p role="alert">{error?.field === 'code' && error.reason === 'mismatch' ? t('twoFactor.wrongCode') : errorMessage(verify.error)}</p>
      )}
      <Button type="submit" variant="primary" disabled={verify.isPending}>
        {t('twoFactor.submit')}
      </Button>
      {!recovery && (
        <p>
          <Button variant="ghost" size="sm" onClick={useRecovery} disabled={verify.isPending}>
            {t('twoFactor.useRecovery')}
          </Button>
        </p>
      )}
    </form>
  )
}
