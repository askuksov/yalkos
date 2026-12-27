import { useTranslation } from 'react-i18next'

import { errorMessage, GraphQLRequestError } from '../../api/client'

/** Text for a failed two-factor action: names a wrong password or code. */
export function useTwoFactorError() {
  const { t } = useTranslation('settings')
  return (err: unknown): string => {
    if (err instanceof GraphQLRequestError && err.reason === 'mismatch') {
      if (err.field === 'password') return t('security.wrongPassword')
      if (err.field === 'code') return t('security.wrongCode')
    }
    return errorMessage(err)
  }
}
