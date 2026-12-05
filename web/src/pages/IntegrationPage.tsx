import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronLeft } from 'lucide-react'
import { useId, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useNavigate, useParams } from 'react-router'

import { errorMessage, GraphQLRequestError, request } from '../api/client'
import { NotFound } from '../app/ProjectRoute'
import { PageHeader } from '../app/PageHeader'
import st from '../app/settings.module.css'
import { EventsTable } from '../features/integrations/EventsTable'
import {
  DeleteGitConnectionMutation,
  GitConnectionQuery,
  ReprocessGitEventMutation,
  RotateGitConnectionSecretMutation,
  UpdateGitConnectionMutation,
} from '../features/integrations/operations'
import { SecretBanner } from '../features/integrations/SecretBanner'
import { SetupSteps } from '../features/integrations/SetupSteps'
import w from '../features/webhooks/webhooks.module.css'
import type { GitConnectionQuery as GitConnectionResult, UpdateGitConnectionInput } from '../gql/graphql'
import { useCopy } from '../lib/clipboard'
import { formatDateTime } from '../lib/date'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { useToast } from '../ui/useToast'

type Conn = GitConnectionResult['gitConnection']

/** One git connection: settings, webhook URL and setup, secret, repositories, event log and delete. */
export function IntegrationPage() {
  const { t } = useTranslation(['integrations', 'common'])
  const { id = '' } = useParams()
  const conn = useQuery({ queryKey: ['gitConnection', id], queryFn: () => request(GitConnectionQuery, { id }), select: (d) => d.gitConnection })

  if (conn.error instanceof GraphQLRequestError && (conn.error.code === 'NOT_FOUND' || conn.error.code === 'INVALID_INPUT')) {
    return <NotFound what="page" />
  }
  if (conn.error) return <p role="alert" className={st.content}>{t('common:status.loadFailed')}</p>
  if (!conn.data) return <p className={st.content}>{t('common:status.loading')}</p>
  return <Loaded conn={conn.data} refreshing={conn.isFetching} onRefresh={() => void conn.refetch()} />
}

function Loaded({ conn, refreshing, onRefresh }: { conn: Conn; refreshing: boolean; onRefresh: () => void }) {
  const { t } = useTranslation(['integrations', 'common'])
  const qc = useQueryClient()
  const toast = useToast()
  const { copy, failed } = useCopy()
  const reprocess = useMutation({
    mutationFn: (id: string) => request(ReprocessGitEventMutation, { id }),
    onSuccess: () => {
      toast.show(t('events.reprocessed'))
      void qc.invalidateQueries({ queryKey: ['gitConnection', conn.id] })
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
  })
  return (
    <>
      <PageHeader
        title={conn.name}
        prefix={
          <Link to="/settings/integrations" aria-label={t('title')} title={t('title')}>
            <ChevronLeft size={16} aria-hidden />
          </Link>
        }
      />
      <div className={st.content}>
        <SettingsForm key={`${conn.name}|${conn.enabled}`} conn={conn} />
        <section className={st.section} aria-labelledby="hook-url-title">
          <h2 id="hook-url-title">{t('webhookUrl')}</h2>
          <div className={st.inlineRow}>
            <code>{conn.webhookUrl}</code>
            <Button size="sm" aria-label={t('copyUrl')} onClick={() => void copy(conn.webhookUrl)}>
              {t('common:actions.copy')}
            </Button>
            {failed && <span role="status">{t('common:status.copyFailed')}</span>}
          </div>
          <details>
            <summary>{t('setup.title')}</summary>
            <SetupSteps url={conn.webhookUrl} provider={conn.provider} />
          </details>
        </section>
        <SecretSection conn={conn} />
        <section className={st.section} aria-labelledby="repos-title">
          <h2 id="repos-title">{t('repositories.title')}</h2>
          {conn.repositories.length === 0 ? (
            <p className={st.muted}>{t('repositories.empty')}</p>
          ) : (
            <table className={st.table} aria-label={t('repositories.title')}>
              <thead>
                <tr>
                  <th>{t('repositories.name')}</th>
                  <th>{t('repositories.lastEvent')}</th>
                </tr>
              </thead>
              <tbody>
                {conn.repositories.map((r) => (
                  <tr key={r.id}>
                    <td>
                      {/^https?:\/\//.test(r.url) ? (
                        <a href={r.url} target="_blank" rel="noopener noreferrer">
                          {r.fullName}
                        </a>
                      ) : (
                        r.fullName
                      )}
                    </td>
                    <td className={st.num}>{r.lastEventAt ? formatDateTime(r.lastEventAt) : t('events.none')}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </section>
        <section className={st.section} aria-labelledby="events-title">
          <div className={w.sectionHead}>
            <h2 id="events-title">{t('events.title')}</h2>
            <Button size="sm" disabled={refreshing} onClick={onRefresh}>
              {t('events.refresh')}
            </Button>
          </div>
          <EventsTable
            events={conn.events}
            reprocessing={reprocess.isPending ? (reprocess.variables ?? null) : null}
            onReprocess={(id) => reprocess.mutate(id)}
          />
        </section>
        <DeleteSection conn={conn} />
      </div>
    </>
  )
}

function SettingsForm({ conn }: { conn: Conn }) {
  const { t } = useTranslation(['integrations', 'common'])
  const qc = useQueryClient()
  const toast = useToast()
  const ids = { name: useId(), enabled: useId() }
  const [name, setName] = useState(conn.name)
  const [enabled, setEnabled] = useState(conn.enabled)
  const update = useMutation({
    mutationFn: (input: UpdateGitConnectionInput) => request(UpdateGitConnectionMutation, { id: conn.id, input }),
    onSuccess: () => {
      toast.show(t('saved'))
      void Promise.all([
        qc.invalidateQueries({ queryKey: ['gitConnection', conn.id] }),
        qc.invalidateQueries({ queryKey: ['gitConnections'] }),
      ])
    },
  })
  const dirty = name.trim() !== conn.name || enabled !== conn.enabled
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const input: UpdateGitConnectionInput = {}
    if (name.trim() !== conn.name) input.name = name.trim()
    if (enabled !== conn.enabled) input.enabled = enabled
    update.mutate(input)
  }
  return (
    <form className={st.section} onSubmit={submit}>
      <div className={w.form}>
        <label htmlFor={ids.name}>{t('form.name')}</label>
        <input id={ids.name} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />
        <span>{t('form.provider')}</span>
        <span>{t(`provider.${conn.provider}`)}</span>
        <label htmlFor={ids.enabled}>{t('form.enabled')}</label>
        <input id={ids.enabled} type="checkbox" className={w.toggle} checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
      </div>
      {update.error && (
        <p role="alert" className={st.error}>
          {errorMessage(update.error)}
        </p>
      )}
      {dirty && (
        <div className={st.actions}>
          <Button type="submit" variant="primary" disabled={update.isPending}>
            {t('form.save')}
          </Button>
        </div>
      )}
    </form>
  )
}

function SecretSection({ conn }: { conn: Conn }) {
  const { t } = useTranslation(['integrations', 'common'])
  const toast = useToast()
  const [confirming, setConfirming] = useState(false)
  const [secret, setSecret] = useState('')
  const rotate = useMutation({
    mutationFn: () => request(RotateGitConnectionSecretMutation, { id: conn.id }),
    onSuccess: (d) => {
      setConfirming(false)
      setSecret(d.rotateGitConnectionSecret)
      toast.show(t('secretSection.rotated'))
    },
    onError: (err) => {
      setConfirming(false)
      toast.show(errorMessage(err), { kind: 'error' })
    },
  })
  return (
    <section className={st.section} aria-labelledby="secret-title">
      <h2 id="secret-title">{t('secretSection.title')}</h2>
      {secret ? (
        <SecretBanner url={conn.webhookUrl} secret={secret} onDone={() => setSecret('')} />
      ) : (
        <div className={st.inlineRow}>
          <p className={st.muted}>{t('secretSection.hint')}</p>
          <Button size="sm" onClick={() => setConfirming(true)}>
            {t('secretSection.rotate')}
          </Button>
        </div>
      )}
      <Dialog open={confirming} onClose={() => setConfirming(false)} title={t('secretSection.rotateTitle')}>
        <p>{t('secretSection.rotateBody')}</p>
        <div className={st.actions}>
          <Button onClick={() => setConfirming(false)}>{t('common:actions.cancel')}</Button>
          <Button variant="primary" disabled={rotate.isPending} onClick={() => rotate.mutate()}>
            {t('secretSection.rotateConfirm')}
          </Button>
        </div>
      </Dialog>
    </section>
  )
}

function DeleteSection({ conn }: { conn: Conn }) {
  const { t } = useTranslation(['integrations', 'common'])
  const qc = useQueryClient()
  const navigate = useNavigate()
  const toast = useToast()
  const [confirming, setConfirming] = useState(false)
  const remove = useMutation({
    mutationFn: () => request(DeleteGitConnectionMutation, { id: conn.id }),
    onSuccess: () => {
      toast.show(t('delete.deleted'))
      void navigate('/settings/integrations', { replace: true })
      qc.removeQueries({ queryKey: ['gitConnection', conn.id] })
      void qc.invalidateQueries({ queryKey: ['gitConnections'] })
    },
    onError: (err) => {
      setConfirming(false)
      toast.show(errorMessage(err), { kind: 'error' })
    },
  })
  return (
    <section className={[st.section, w.danger].join(' ')}>
      <div>
        <Button variant="danger" onClick={() => setConfirming(true)}>
          {t('delete.button')}
        </Button>
      </div>
      <Dialog open={confirming} onClose={() => setConfirming(false)} title={t('delete.title')}>
        <p>{t('delete.body')}</p>
        <div className={st.actions}>
          <Button onClick={() => setConfirming(false)}>{t('common:actions.cancel')}</Button>
          <Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>
            {t('delete.confirm')}
          </Button>
        </div>
      </Dialog>
    </section>
  )
}
