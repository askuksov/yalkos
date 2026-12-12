import { useTranslation } from 'react-i18next'

import { useProjects } from '../../api/hooks'
import type { GitProvider } from '../../gql/graphql'
import s from './integrations.module.css'

/** Translation keys of the webhook setup steps, in order, per provider. */
const steps = {
  FORGEJO: [
    'setup.forgejo.step1',
    'setup.forgejo.step2',
    'setup.forgejo.step3',
    'setup.forgejo.step4',
    'setup.forgejo.step5',
    'setup.forgejo.step6',
    'setup.forgejo.step7',
  ],
  GITHUB: [
    'setup.github.step1',
    'setup.github.step2',
    'setup.github.step3',
    'setup.github.step4',
    'setup.github.step5',
    'setup.github.step6',
  ],
  GITLAB: [
    'setup.gitlab.step1',
    'setup.gitlab.step2',
    'setup.gitlab.step3',
    'setup.gitlab.step4',
    'setup.gitlab.step5',
    'setup.gitlab.step6',
    'setup.gitlab.step7',
  ],
  BITBUCKET: [
    'setup.bitbucket.step1',
    'setup.bitbucket.step2',
    'setup.bitbucket.step3',
    'setup.bitbucket.step4',
    'setup.bitbucket.step5',
    'setup.bitbucket.step6',
  ],
} as const satisfies Record<GitProvider, readonly string[]>

/** How to add the connection's webhook at its hosting; nothing for a provider without steps yet. */
export function SetupSteps({ url, provider }: { url: string; provider: GitProvider }) {
  const { t } = useTranslation('integrations')
  const base = new URL(url).origin
  const keys: readonly (typeof steps)[GitProvider][number][] | undefined = steps[provider]
  if (!keys) return null
  return (
    <ol className={s.steps}>
      {keys.map((k) => (
        <li key={k}>{t(k, { url, base, interpolation: { escapeValue: false } })}</li>
      ))}
      {provider === 'GITHUB' && <GitHubAutolinks base={base} />}
    </ol>
  )
}

/** The optional autolink step: one line per project key. */
function GitHubAutolinks({ base }: { base: string }) {
  const { t } = useTranslation('integrations')
  const keys = (useProjects().data ?? []).map((p) => p.key)
  return (
    <li>
      {t('setup.github.autolink', { base, interpolation: { escapeValue: false } })}
      <ul>
        {(keys.length > 0 ? keys : ['KEY']).map((key) => (
          <li key={key}>
            {t('setup.github.autolinkLine', { key, base, interpolation: { escapeValue: false } })}
          </li>
        ))}
      </ul>
    </li>
  )
}
