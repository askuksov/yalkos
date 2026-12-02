import { useTranslation } from 'react-i18next'

import s from './integrations.module.css'

const steps = ['step1', 'step2', 'step3', 'step4', 'step5', 'step6', 'step7'] as const

/** How to add the connection's webhook in Forgejo. */
export function SetupSteps({ url }: { url: string }) {
  const { t } = useTranslation('integrations')
  const base = new URL(url).origin
  return (
    <ol className={s.steps}>
      {steps.map((k) => (
        <li key={k}>{t(`setup.${k}`, { url, base, interpolation: { escapeValue: false } })}</li>
      ))}
    </ol>
  )
}
