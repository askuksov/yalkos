import { useTranslation } from 'react-i18next'

type FieldProps = { value: string; onChange: (value: string) => void; autoFocus?: boolean }

export function PasswordField({ value, onChange, autoFocus }: FieldProps) {
  const { t } = useTranslation('settings')
  return (
    <label>
      {t('security.password')}
      <input type="password" autoComplete="current-password" value={value} onChange={(e) => onChange(e.target.value)} autoFocus={autoFocus} required />
    </label>
  )
}

/** A code of the authenticator; with recovery, a recovery code is accepted too. */
export function CodeField({ value, onChange, autoFocus, recovery = false }: FieldProps & { recovery?: boolean }) {
  const { t } = useTranslation('settings')
  return (
    <label>
      {t(recovery ? 'security.codeOrRecovery' : 'security.code')}
      <input
        autoComplete="one-time-code"
        inputMode={recovery ? 'text' : 'numeric'}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        autoFocus={autoFocus}
        required
      />
    </label>
  )
}
