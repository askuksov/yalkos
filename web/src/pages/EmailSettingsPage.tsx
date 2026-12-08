import { useMutation, useQuery } from '@tanstack/react-query'
import { Mail } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { errorMessage, request } from '../api/client'
import { EmailSettingsQuery, SendTestEmailMutation } from '../api/operations'
import { PageHeader } from '../app/PageHeader'
import st from '../app/settings.module.css'
import type { EmailSettingsQuery as EmailSettingsResult } from '../gql/graphql'
import { Button } from '../ui/Button'

const docsURL = 'https://github.com/askuksov/yalkos/blob/main/docs/install.md#email'

type Settings = EmailSettingsResult['emailSettings']

/** Settings → Email: the SMTP configuration (read-only, set by the server's environment) and a test send. */
export function EmailSettingsPage() {
  const { t } = useTranslation(['email', 'common'])
  const settings = useQuery({ queryKey: ['emailSettings'], queryFn: () => request(EmailSettingsQuery), select: (d) => d.emailSettings })
  const s = settings.data
  return (
    <>
      <PageHeader title={t('title')} />
      <div className={st.content}>
        <p className={st.muted}>{t('description')}</p>
        {settings.error && <p role="alert">{t('common:status.loadFailed')}</p>}
        {s && !s.enabled && (
          <section className={st.section}>
            <p>{t('off')}</p>
            <p>
              <a href={docsURL} target="_blank" rel="noreferrer">
                {t('docs')}
              </a>
            </p>
          </section>
        )}
        {s?.enabled && <Configured settings={s} />}
      </div>
    </>
  )
}

function Configured({ settings: s }: { settings: Settings }) {
  const { t } = useTranslation('email')
  const send = useMutation({ mutationFn: () => request(SendTestEmailMutation) })
  const result = send.data?.sendTestEmail
  return (
    <>
      {s.baseUrlIsLocal && (
        <div role="note" className={st.banner} data-tone="danger">
          <p>{t('localBaseUrl', { url: s.baseUrl })}</p>
        </div>
      )}
      <section className={st.section}>
        <dl className={st.facts} aria-label={t('fields.label')}>
          <dt>{t('fields.host')}</dt>
          <dd>{s.host}</dd>
          <dt>{t('fields.port')}</dt>
          <dd className={st.num}>{s.port}</dd>
          <dt>{t('fields.tls')}</dt>
          <dd>{s.tls && t(`tls.${s.tls}`)}</dd>
          <dt>{t('fields.from')}</dt>
          <dd>{s.from}</dd>
          <dt>{t('fields.username')}</dt>
          <dd>{s.usernameSet ? t('username.set') : t('username.notSet')}</dd>
          <dt>{t('fields.baseUrl')}</dt>
          <dd>{s.baseUrl}</dd>
        </dl>
      </section>
      <section className={st.section}>
        <p className={st.hint}>{t('test.hint')}</p>
        <div className={st.inlineRow}>
          <Button icon={<Mail size={14} aria-hidden />} disabled={send.isPending} onClick={() => send.mutate()}>
            {send.isPending ? t('test.sending') : t('test.button')}
          </Button>
        </div>
        {result?.ok && <p role="status">{t('test.sent', { email: result.sentTo })}</p>}
        {result && !result.ok && <p role="alert">{result.error}</p>}
        {send.error && <p role="alert">{errorMessage(send.error)}</p>}
      </section>
    </>
  )
}
