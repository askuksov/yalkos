import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useId, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useNavigate } from 'react-router'

import { errorMessage, request } from '../api/client'
import { PageHeader } from '../app/PageHeader'
import st from '../app/settings.module.css'
import { CreateGitConnectionMutation, GitConnectionsQuery } from '../features/integrations/operations'
import { SecretBanner } from '../features/integrations/SecretBanner'
import { SetupSteps } from '../features/integrations/SetupSteps'
import w from '../features/webhooks/webhooks.module.css'
import type { GitConnectionsQuery as GitConnectionsResult, GitProvider } from '../gql/graphql'
import { formatDateTime } from '../lib/date'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'

type Row = GitConnectionsResult['gitConnections'][number]

/** Settings → Integrations: the git hostings that send events, and "New connection". */
export function IntegrationsPage() {
  const { t } = useTranslation(['integrations', 'common'])
  const list = useQuery({ queryKey: ['gitConnections'], queryFn: () => request(GitConnectionsQuery), select: (d) => d.gitConnections })
  const [creating, setCreating] = useState(false)
  const rows = list.data ?? []
  return (
    <>
      <PageHeader title={t('title')}>
        <Button size="sm" variant="primary" icon={<Plus size={14} aria-hidden />} onClick={() => setCreating(true)}>
          {t('new')}
        </Button>
      </PageHeader>
      <div className={st.content}>
        <p className={st.muted}>{t('description')}</p>
        {list.error && <p role="alert">{t('common:status.loadFailed')}</p>}
        {list.data && rows.length === 0 && <p>{t('empty')}</p>}
        {rows.length > 0 && (
          <table className={st.table}>
            <thead>
              <tr>
                <th>{t('list.name')}</th>
                <th>{t('list.provider')}</th>
                <th>{t('list.repositories')}</th>
                <th>{t('list.lastEvent')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <ConnectionRow key={row.id} row={row} />
              ))}
            </tbody>
          </table>
        )}
      </div>
      <Dialog open={creating} onClose={() => setCreating(false)} title={t('new')} wide>
        {creating && <NewConnection onClose={() => setCreating(false)} />}
      </Dialog>
    </>
  )
}

function ConnectionRow({ row }: { row: Row }) {
  const { t } = useTranslation('integrations')
  const navigate = useNavigate()
  const path = `/settings/integrations/${row.id}`
  return (
    <tr
      className={w.clickable}
      onClick={(e) => {
        // A click on the link itself already navigates.
        if (!(e.target as HTMLElement).closest('a')) void navigate(path)
      }}
    >
      <td>
        <div className={w.nameCell}>
          <Link to={path}>{row.name}</Link>
        </div>
      </td>
      <td>{t(`provider.${row.provider}`)}</td>
      <td className={st.num}>{row.repositories.length}</td>
      <td className={st.num}>{row.lastEventAt ? formatDateTime(row.lastEventAt) : t('list.noEvents')}</td>
    </tr>
  )
}

function NewConnection({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation(['integrations', 'common'])
  const qc = useQueryClient()
  const navigate = useNavigate()
  const ids = { name: useId(), provider: useId() }
  const [name, setName] = useState('')
  const [provider, setProvider] = useState<GitProvider>('FORGEJO')
  const create = useMutation({
    mutationFn: () => request(CreateGitConnectionMutation, { input: { name: name.trim(), provider } }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['gitConnections'] }),
  })
  const created = create.data?.createGitConnection
  if (created) {
    return (
      <div className={st.section}>
        <SecretBanner
          url={created.connection.webhookUrl}
          secret={created.secret}
          onDone={() => {
            onClose()
            void navigate(`/settings/integrations/${created.connection.id}`)
          }}
        />
        <h3>{t('setup.title')}</h3>
        <SetupSteps url={created.connection.webhookUrl} provider={created.connection.provider} />
      </div>
    )
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    create.mutate()
  }
  return (
    <form className={st.section} onSubmit={submit}>
      <div className={w.form}>
        <label htmlFor={ids.name}>{t('form.name')}</label>
        <input id={ids.name} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />
        <label htmlFor={ids.provider}>{t('form.provider')}</label>
        <select id={ids.provider} value={provider} onChange={(e) => setProvider(e.target.value as GitProvider)}>
          <option value="FORGEJO">{t('provider.FORGEJO')}</option>
          <option value="GITHUB">{t('provider.GITHUB')}</option>
          <option value="GITLAB">{t('provider.GITLAB')}</option>
          <option value="BITBUCKET">{t('provider.BITBUCKET')}</option>
        </select>
      </div>
      {create.error && (
        <p role="alert" className={st.error}>
          {errorMessage(create.error)}
        </p>
      )}
      <div className={st.actions}>
        <Button onClick={onClose}>{t('common:actions.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={create.isPending}>
          {t('form.create')}
        </Button>
      </div>
    </form>
  )
}
