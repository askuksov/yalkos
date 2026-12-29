import { useMutation } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { request } from '../../api/client'
import { ConfirmTwoFactorSetupMutation, ReplaceAuthenticatorMutation, StartTwoFactorSetupMutation } from '../../api/operations'
import st from '../../app/settings.module.css'
import { useCopy } from '../../lib/clipboard'
import { Button } from '../../ui/Button'
import { useTwoFactorError } from './errorText'
import { CodeField, PasswordField } from './Fields'
import { QrCode } from './QrCode'
import { RecoveryCodes } from './RecoveryCodes'
import { useEditHidesError } from './useEditHidesError'

type Setup = { secret: string; otpauthUri: string }

type Props = {
  /** replace also asks for a code of the authenticator in use. */
  mode: 'setup' | 'replace'
  /** Called once the recovery codes are saved. */
  onDone: () => void
  /** Offers to leave before the new authenticator is confirmed. */
  onCancel?: () => void
}

/**
 * Connects an authenticator: password, then the QR code and a code made from
 * it, then the recovery codes. Secret and codes live in component state only.
 */
export function SetupFlow({ mode, onDone, onCancel }: Props) {
  const { t } = useTranslation(['settings', 'common'])
  const errorText = useTwoFactorError()
  const [password, setPassword] = useState('')
  const [current, setCurrent] = useState('')
  const [code, setCode] = useState('')
  const [setup, setSetup] = useState<Setup | null>(null)
  const [codes, setCodes] = useState<string[] | null>(null)
  // gcTime 0: the mutation cache keeps neither the password nor the answers.
  const start = useMutation({
    gcTime: 0,
    mutationFn: async (): Promise<Setup> =>
      mode === 'replace'
        ? (await request(ReplaceAuthenticatorMutation, { password, code: current })).replaceAuthenticator
        : (await request(StartTwoFactorSetupMutation, { password })).startTwoFactorSetup,
    onSuccess: (data) => {
      setSetup(data)
      setPassword('')
      setCurrent('')
    },
  })
  const confirm = useMutation({
    gcTime: 0,
    mutationFn: () => request(ConfirmTwoFactorSetupMutation, { code }),
    onSuccess: (data) => {
      setCodes(data.confirmTwoFactorSetup)
      setSetup(null)
    },
  })
  const startError = useEditHidesError(start.error)
  const confirmError = useEditHidesError(confirm.error)

  if (codes) return <RecoveryCodes codes={codes} onDone={onDone} />

  const submit = (action: () => void) => (e: FormEvent) => {
    e.preventDefault()
    action()
  }
  // Leaving while a request runs would lose its answer.
  const cancel = onCancel && (
    <Button onClick={onCancel} disabled={start.isPending || confirm.isPending}>
      {t('common:actions.cancel')}
    </Button>
  )

  if (!setup) {
    return (
      <form onSubmit={submit(() => start.mutate())}>
        <PasswordField value={password} onChange={startError.onEdit(setPassword)} autoFocus />
        {mode === 'replace' && <CodeField value={current} onChange={startError.onEdit(setCurrent)} recovery />}
        {startError.error && <p role="alert">{errorText(startError.error)}</p>}
        <div className={st.inlineRow}>
          <Button type="submit" variant="primary" disabled={start.isPending}>
            {t('security.continue')}
          </Button>
          {cancel}
        </div>
      </form>
    )
  }
  return (
    <form onSubmit={submit(() => confirm.mutate())}>
      <p>{t('security.scan')}</p>
      <QrCode value={setup.otpauthUri} />
      <ManualKey secret={setup.secret} />
      <CodeField value={code} onChange={confirmError.onEdit(setCode)} autoFocus />
      {confirmError.error && <p role="alert">{errorText(confirmError.error)}</p>}
      <div className={st.inlineRow}>
        <Button type="submit" variant="primary" disabled={confirm.isPending}>
          {t('security.confirm')}
        </Button>
        {cancel}
      </div>
    </form>
  )
}

/** The secret for typing it in, in groups of four. */
function ManualKey({ secret }: { secret: string }) {
  const { t } = useTranslation(['settings', 'common'])
  const { copy, failed } = useCopy()
  return (
    <>
      <p>{t('security.manualKey')}</p>
      <div className={st.inlineRow}>
        <code>{secret.match(/.{1,4}/g)?.join(' ')}</code>
        <Button size="sm" aria-label={t('security.copyKey')} onClick={() => void copy(secret)}>
          {t('common:actions.copy')}
        </Button>
        {failed && <span role="status">{t('common:status.copyFailed')}</span>}
      </div>
    </>
  )
}
