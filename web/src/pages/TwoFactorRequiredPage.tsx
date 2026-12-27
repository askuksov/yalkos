import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Navigate, useNavigate } from 'react-router'

import { errorMessage, request } from '../api/client'
import { ViewerQuery } from '../api/operations'
import { useLogout } from '../auth/useLogout'
import { SetupFlow } from '../features/two-factor/SetupFlow'
import { Button } from '../ui/Button'
import { Layout } from './Layout'

/** All a session can do while the workspace requires two-factor authentication it has not set up. */
export function TwoFactorRequiredPage() {
  const { t } = useTranslation('settings')
  const qc = useQueryClient()
  const navigate = useNavigate()
  const logout = useLogout()
  const viewer = useQuery({ queryKey: ['viewer'], queryFn: () => request(ViewerQuery) })
  // Read once: a refetch after the confirmation says false while the recovery codes are still shown.
  const [required] = useState(() => viewer.data?.twoFactorStatus?.setupRequired === true)
  if (!required) return <Navigate to="/settings/security" replace />
  const enter = () => {
    void qc.resetQueries()
    navigate('/', { replace: true })
  }
  return (
    <Layout title={t('security.title')}>
      <p>{t('security.required')}</p>
      <SetupFlow mode="setup" onDone={enter} />
      {logout.error && <p role="alert">{errorMessage(logout.error)}</p>}
      <p>
        <Button variant="ghost" size="sm" disabled={logout.isPending} onClick={() => logout.mutate()}>
          {t('security.signOut')}
        </Button>
      </p>
    </Layout>
  )
}
