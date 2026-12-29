import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation } from 'react-router'

import { request } from '../api/client'
import { DisableTwoFactorMutation, RegenerateRecoveryCodesMutation, TwoFactorStatusQuery } from '../api/operations'
import { PageHeader } from '../app/PageHeader'
import st from '../app/settings.module.css'
import { FEW_RECOVERY_CODES } from '../auth/recoveryCodes'
import { useTwoFactorError } from '../features/two-factor/errorText'
import { CodeField, PasswordField } from '../features/two-factor/Fields'
import { RecoveryCodes } from '../features/two-factor/RecoveryCodes'
import { SetupFlow } from '../features/two-factor/SetupFlow'
import { useEditHidesError } from '../features/two-factor/useEditHidesError'
import type { TwoFactorStatusQuery as TwoFactorStatusResult } from '../gql/graphql'
import { Button } from '../ui/Button'

type Status = TwoFactorStatusResult['twoFactorStatus']
type Action = 'setup' | 'replace' | 'regenerate' | 'disable'

const setupDocsURL = 'https://github.com/askuksov/yalkos/blob/main/docs/install.md#secret-key'

/** Settings → Security: two-factor authentication of the signed-in user. */
export function SecurityPage() {
  const { t } = useTranslation(['settings', 'common'])
  const qc = useQueryClient()
  const status = useQuery({ queryKey: ['twoFactorStatus'], queryFn: () => request(TwoFactorStatusQuery), select: (d) => d.twoFactorStatus })
  // The open form. It stays whatever the status becomes, so that new recovery
  // codes are not taken away before they are saved.
  const [action, setAction] = useState<Action | null>(null)
  // Set by a sign-in with a recovery code when few are left; the note goes once there is a new set.
  const signedInWithRecovery = (useLocation().state as { recoveryCodesLeft?: number } | null)?.recoveryCodesLeft !== undefined
  const refresh = () => void qc.invalidateQueries({ queryKey: ['twoFactorStatus'] })
  const close = () => {
    setAction(null)
    refresh()
  }
  const s = status.data
  return (
    <>
      <PageHeader title={t('security.title')} />
      <div className={st.content}>
        <p className={st.muted}>{t('security.hint')}</p>
        {status.error && !s && <p role="alert">{t('common:status.loadFailed')}</p>}
        {signedInWithRecovery && !action && s?.enabled && s.recoveryCodesLeft <= FEW_RECOVERY_CODES && (
          <div role="note" className={st.banner}>
            <p>{t('security.recoveryUsed', { count: s.recoveryCodesLeft })}</p>
          </div>
        )}
        {action === 'setup' || action === 'replace' ? (
          <SetupFlow mode={action} onDone={close} onCancel={close} />
        ) : action === 'regenerate' ? (
          <Regenerate onClose={close} />
        ) : action === 'disable' ? (
          <TurnOff onClose={close} />
        ) : (
          s && <Overview status={s} onAction={setAction} />
        )}
      </div>
    </>
  )
}

function Overview({ status: s, onAction }: { status: Status; onAction: (action: Action) => void }) {
  const { t } = useTranslation('settings')
  if (!s.available) {
    return (
      <section className={st.section}>
        <p>{t('security.unavailable')}</p>
        <p>
          <a href={setupDocsURL} target="_blank" rel="noreferrer">
            {t('security.setupDocs')}
          </a>
        </p>
      </section>
    )
  }
  if (!s.enabled) {
    return (
      <section className={st.section}>
        <p>{t('security.off')}</p>
        <div className={st.inlineRow}>
          <Button variant="primary" onClick={() => onAction('setup')}>
            {t('security.turnOn')}
          </Button>
        </div>
      </section>
    )
  }
  return (
    <section className={st.section}>
      <p>{t('security.on')}</p>
      <p>{t('security.codesLeft', { count: s.recoveryCodesLeft })}</p>
      <div className={st.inlineRow}>
        <Button onClick={() => onAction('regenerate')}>{t('security.regenerate')}</Button>
        <Button onClick={() => onAction('replace')}>{t('security.replace')}</Button>
        {!s.required && (
          <Button variant="danger" onClick={() => onAction('disable')}>
            {t('security.turnOff')}
          </Button>
        )}
      </div>
      {s.required && <p className={st.hint}>{t('security.turnOffRequired')}</p>}
    </section>
  )
}

function Regenerate({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation(['settings', 'common'])
  const errorText = useTwoFactorError()
  const [code, setCode] = useState('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const regenerate = useMutation({
    gcTime: 0,
    mutationFn: () => request(RegenerateRecoveryCodesMutation, { code }),
    onSuccess: (data) => setCodes(data.regenerateRecoveryCodes),
  })
  const shown = useEditHidesError(regenerate.error)
  if (codes) return <RecoveryCodes codes={codes} onDone={onClose} />
  const submit = (e: FormEvent) => {
    e.preventDefault()
    regenerate.mutate()
  }
  return (
    <form onSubmit={submit}>
      <CodeField value={code} onChange={shown.onEdit(setCode)} autoFocus />
      {shown.error && <p role="alert">{errorText(shown.error)}</p>}
      <div className={st.inlineRow}>
        <Button type="submit" variant="primary" disabled={regenerate.isPending}>
          {t('security.regenerateSubmit')}
        </Button>
        <Button onClick={onClose} disabled={regenerate.isPending}>
          {t('common:actions.cancel')}
        </Button>
      </div>
    </form>
  )
}

function TurnOff({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation(['settings', 'common'])
  const errorText = useTwoFactorError()
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const disable = useMutation({
    gcTime: 0,
    mutationFn: () => request(DisableTwoFactorMutation, { password, code }),
    onSuccess: onClose,
  })
  const shown = useEditHidesError(disable.error)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    disable.mutate()
  }
  return (
    <form onSubmit={submit}>
      <PasswordField value={password} onChange={shown.onEdit(setPassword)} autoFocus />
      <CodeField value={code} onChange={shown.onEdit(setCode)} recovery />
      {shown.error && <p role="alert">{errorText(shown.error)}</p>}
      <div className={st.inlineRow}>
        <Button type="submit" variant="danger" disabled={disable.isPending}>
          {t('security.turnOffSubmit')}
        </Button>
        <Button onClick={onClose} disabled={disable.isPending}>
          {t('common:actions.cancel')}
        </Button>
      </div>
    </form>
  )
}
