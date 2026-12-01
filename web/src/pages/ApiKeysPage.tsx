import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useRef, useState } from 'react'
import { Trans, useTranslation } from 'react-i18next'

import { PageHeader } from '../app/PageHeader'
import st from '../app/settings.module.css'
import { errorMessage, request } from '../api/client'
import { ApiKeysQuery, CreateApiKeyMutation, RevokeApiKeyMutation } from '../api/operations'
import { useCopy } from '../lib/clipboard'
import { formatDateTime } from '../lib/date'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { AgentSetup } from './AgentSetup'
import { InsecureTransportNotice } from './InsecureTransportNotice'

export function ApiKeysPage() {
  const { t } = useTranslation(['settings', 'common'])
  const qc = useQueryClient()
  const keys = useQuery({ queryKey: ['apiKeys'], queryFn: () => request(ApiKeysQuery) })
  const [name, setName] = useState('')
  const nameId = useId()
  const nameRef = useRef<HTMLInputElement>(null)
  const copyRef = useRef<HTMLButtonElement>(null)
  const [created, setCreated] = useState('')
  const { copy, failed, reset } = useCopy()
  const refresh = () => qc.invalidateQueries({ queryKey: ['apiKeys'] })
  const create = useMutation({
    mutationFn: () => request(CreateApiKeyMutation, { name }),
    onSuccess: (d) => {
      setCreated(d.createApiKey.key)
      setName('')
      void refresh()
    },
  })
  // The key waiting for confirmation in the Revoke dialog.
  const [revoking, setRevoking] = useState<{ id: string; name: string } | null>(null)
  // Failed revokes by key id: a later revoke of another key must not hide an earlier error.
  const [revokeErrors, setRevokeErrors] = useState<Record<string, string>>({})
  const revoke = useMutation({
    mutationFn: ({ id }: { id: string; name: string }) => request(RevokeApiKeyMutation, { id }),
    onMutate: ({ id }) =>
      setRevokeErrors((cur) => {
        const next = { ...cur }
        delete next[id]
        return next
      }),
    onSuccess: refresh,
    onError: (err, { id, name }) => setRevokeErrors((cur) => ({ ...cur, [id]: t('apiKeys.revokeFailed', { name, error: errorMessage(err) }) })),
    // Close only the confirmation this request came from; a newer one for another key stays open.
    onSettled: (_data, _error, { id }) => setRevoking((cur) => (cur?.id === id ? null : cur)),
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    create.mutate()
  }

  return (
    <>
      <PageHeader title={t('apiKeys.title')} />
      <div className={st.content}>
        <InsecureTransportNotice />
        <p className={st.muted}>
          <Trans t={t} i18nKey="apiKeys.hint" values={{ header: t('apiKeys.headerExample') }} components={{ code: <code /> }} />
        </p>
        {created ? (
          <section className={st.banner} data-stack="">
            <p>
              <strong>{t('apiKeys.once')}</strong> {t('apiKeys.copyNow')}
            </p>
            <div className={st.inlineRow}>
              <code>{created}</code>
              <Button ref={copyRef} size="sm" aria-label={t('apiKeys.copyKey')} onClick={() => void copy(created)}>
                {t('common:actions.copy')}
              </Button>
              <Button
                size="sm"
                onClick={() => {
                  setCreated('')
                  reset()
                }}
              >
                {t('common:actions.done')}
              </Button>
              {failed && <span role="status">{t('common:status.copyFailed')}</span>}
            </div>
          </section>
        ) : (
          <form onSubmit={submit} className={st.inlineRow}>
            <label htmlFor={nameId}>{t('apiKeys.name')}</label>
            <input
              id={nameId}
              ref={nameRef}
              className={st.grow}
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
              maxLength={100}
            />
            <Button type="submit" variant="primary" disabled={create.isPending}>
              {t('apiKeys.create')}
            </Button>
          </form>
        )}
        {create.error && <p role="alert">{errorMessage(create.error)}</p>}
        {Object.entries(revokeErrors).map(([id, text]) => (
          <p key={id} role="alert">
            {text}
          </p>
        ))}
        <div className={st.tableWrap}>
          <table className={st.table}>
            <thead>
              <tr>
                <th>{t('members.name')}</th>
                <th>{t('apiKeys.key')}</th>
                <th>{t('apiKeys.created')}</th>
                <th>{t('apiKeys.lastUsed')}</th>
                <th>
                  <span className={st.srOnly}>{t('actionsColumn')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {keys.data?.apiKeys.length === 0 && (
                <tr>
                  <td colSpan={5} className={st.muted}>
                    {t('apiKeys.empty')}
                  </td>
                </tr>
              )}
              {keys.data?.apiKeys.map((k) => (
                <tr key={k.id}>
                  <td className={st.wrap}>{k.name}</td>
                  <td>
                    <code>{k.displayPrefix}</code>
                  </td>
                  <td className={st.num}>{formatDateTime(k.createdAt)}</td>
                  <td className={st.num}>{k.lastUsedAt ? formatDateTime(k.lastUsedAt) : t('apiKeys.never')}</td>
                  <td className={st.end}>
                    <Button size="sm" aria-label={t('apiKeys.revokeKey', { name: k.name })} onClick={() => setRevoking({ id: k.id, name: k.name })}>
                      {t('apiKeys.revoke')}
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <Dialog
          open={revoking !== null}
          onClose={() => setRevoking(null)}
          title={t('apiKeys.revokeTitle', { name: revoking?.name ?? '' })}
          fallbackFocus={() => nameRef.current ?? copyRef.current}
        >
          <p>{t('apiKeys.revokeBody')}</p>
          <div className={st.actions}>
            <Button onClick={() => setRevoking(null)}>{t('common:actions.cancel')}</Button>
            <Button variant="danger" disabled={revoke.isPending} onClick={() => revoking && revoke.mutate(revoking)}>
              {t('apiKeys.revoke')}
            </Button>
          </div>
        </Dialog>
        {/* Remount on a key change so a copy failure or an in-flight copy of the old snippet is dropped. */}
        <AgentSetup key={created || 'none'} apiKey={created} />
      </div>
    </>
  )
}
