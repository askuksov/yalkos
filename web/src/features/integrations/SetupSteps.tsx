import { useTranslation } from 'react-i18next'

import { useProjects } from '../../api/hooks'
import type { GitProvider } from '../../gql/graphql'
import s from './integrations.module.css'

const forgejoSteps = [
  'setup.forgejo.step1',
  'setup.forgejo.step2',
  'setup.forgejo.step3',
  'setup.forgejo.step4',
  'setup.forgejo.step5',
  'setup.forgejo.step6',
  'setup.forgejo.step7',
] as const
const githubSteps = [
  'setup.github.step1',
  'setup.github.step2',
  'setup.github.step3',
  'setup.github.step4',
  'setup.github.step5',
  'setup.github.step6',
] as const
const gitlabSteps = [
  'setup.gitlab.step1',
  'setup.gitlab.step2',
  'setup.gitlab.step3',
  'setup.gitlab.step4',
  'setup.gitlab.step5',
  'setup.gitlab.step6',
  'setup.gitlab.step7',
] as const
const bitbucketSteps = [
  'setup.bitbucket.step1',
  'setup.bitbucket.step2',
  'setup.bitbucket.step3',
  'setup.bitbucket.step4',
  'setup.bitbucket.step5',
  'setup.bitbucket.step6',
] as const

/** How to add the connection's webhook at its hosting; nothing for a provider without steps yet. */
export function SetupSteps({ url, provider }: { url: string; provider: GitProvider }) {
  const { t } = useTranslation('integrations')
  const base = new URL(url).origin
  if (provider === 'FORGEJO') {
    return (
      <ol className={s.steps}>
        {forgejoSteps.map((k) => (
          <li key={k}>{t(k, { url, base, interpolation: { escapeValue: false } })}</li>
        ))}
      </ol>
    )
  }
  if (provider === 'GITHUB') {
    return (
      <ol className={s.steps}>
        {githubSteps.map((k) => (
          <li key={k}>{t(k, { url, base, interpolation: { escapeValue: false } })}</li>
        ))}
        <GitHubAutolinks base={base} />
      </ol>
    )
  }
  if (provider === 'GITLAB') {
    return (
      <ol className={s.steps}>
        {gitlabSteps.map((k) => (
          <li key={k}>{t(k, { url, base, interpolation: { escapeValue: false } })}</li>
        ))}
      </ol>
    )
  }
  if (provider === 'BITBUCKET') {
    return (
      <ol className={s.steps}>
        {bitbucketSteps.map((k) => (
          <li key={k}>{t(k, { url, base, interpolation: { escapeValue: false } })}</li>
        ))}
      </ol>
    )
  }
  return null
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
