import { type FormEvent, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorMessage } from '../../api/client'
import st from '../../app/settings.module.css'
import { formatDateTime } from '../../lib/date'
import { Button } from '../../ui/Button'
import { Dialog } from '../../ui/Dialog'
import { agoLabel } from '../inbox/inbox'
import { type Channel, useDeleteChannel, useRenameChannel, useTestChannel } from './notifications'
import s from './notifications.module.css'

/** The viewer's channels, each with its last result and the actions Send test, Rename and Remove. */
export function ChannelList({ channels, now, fallbackFocus }: { channels: Channel[]; now: number; fallbackFocus?: () => HTMLElement | null }) {
  const { t } = useTranslation(['notifications', 'common'])
  const remove = useDeleteChannel()
  // The channel waiting for confirmation in the Remove dialog.
  const [removing, setRemoving] = useState<Channel | null>(null)

  if (channels.length === 0) return <p className={st.muted}>{t('channels.empty')}</p>
  return (
    <>
      <div className={st.tableWrap}>
        <table className={st.table} aria-label={t('channels.label')}>
          <thead>
            <tr>
              <th scope="col">{t('channels.name')}</th>
              <th scope="col">{t('channels.address')}</th>
              <th scope="col">{t('channels.result')}</th>
              <th scope="col">
                <span className={st.srOnly}>{t('channels.actions')}</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {channels.map((c) => (
              <ChannelRow key={c.id} channel={c} now={now} onRemove={() => setRemoving(c)} />
            ))}
          </tbody>
        </table>
      </div>
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        title={t('channels.removeTitle', { name: removing?.name ?? '' })}
        fallbackFocus={fallbackFocus}
      >
        <p>{t('channels.removeBody')}</p>
        <div className={st.actions}>
          <Button onClick={() => setRemoving(null)}>{t('common:actions.cancel')}</Button>
          <Button
            variant="danger"
            disabled={remove.isPending}
            onClick={() => removing && remove.mutate(removing.id, { onSettled: () => setRemoving(null) })}
          >
            {t('channels.remove')}
          </Button>
        </div>
      </Dialog>
    </>
  )
}

function ChannelRow({ channel: c, now, onRemove }: { channel: Channel; now: number; onRemove: () => void }) {
  const { t } = useTranslation(['notifications', 'common'])
  const test = useTestChannel()
  const [renaming, setRenaming] = useState(false)

  // The newer of the last success and the last failure tells how the channel is doing.
  const failing = !!c.lastError && (!c.lastSuccessAt || !c.lastErrorAt || Date.parse(c.lastErrorAt) >= Date.parse(c.lastSuccessAt))
  const result = test.data?.testNotificationChannel

  return (
    <tr>
      <td className={st.wrap}>
        {renaming ? (
          <RenameForm channel={c} onDone={() => setRenaming(false)} />
        ) : (
          <>
            <span className={s.channelName}>{c.name}</span>
            <span className={s.kind}>{t(`kinds.${c.kind}`)}</span>
          </>
        )}
      </td>
      <td className={st.wrap}>
        <code className={s.address}>{c.target}</code>
      </td>
      <td className={st.wrap}>
        {failing ? (
          <span className={s.failed} title={c.lastErrorAt ? formatDateTime(c.lastErrorAt) : undefined}>
            {t('channels.error', { error: c.lastError })}
          </span>
        ) : c.lastSuccessAt ? (
          <span title={formatDateTime(c.lastSuccessAt)}>{t('channels.lastSent', { when: agoLabel(t, c.lastSuccessAt, now) })}</span>
        ) : (
          <span className={st.muted}>{t('channels.never')}</span>
        )}
        {test.isPending && <p role="status" className={st.hint}>{t('channels.testing')}</p>}
        {!test.isPending && result?.ok && <p role="status" className={st.hint}>{t('channels.testOk')}</p>}
        {!test.isPending && result && !result.ok && (
          <p role="alert" className={`${st.error} ${s.failed}`}>
            {t('channels.testFailed', { error: result.error ?? '' })}
          </p>
        )}
        {!test.isPending && test.error && (
          <p role="alert" className={`${st.error} ${s.failed}`}>
            {t('channels.testFailed', { error: errorMessage(test.error) })}
          </p>
        )}
      </td>
      <td className={`${st.end} ${s.actions}`}>
        <Button size="sm" aria-label={t('channels.testLabel', { name: c.name })} disabled={test.isPending} onClick={() => test.mutate(c.id)}>
          {t('channels.test')}
        </Button>
        <Button size="sm" aria-label={t('channels.renameLabel', { name: c.name })} onClick={() => setRenaming(true)}>
          {t('channels.rename')}
        </Button>
        <Button size="sm" aria-label={t('channels.removeLabel', { name: c.name })} onClick={onRemove}>
          {t('channels.remove')}
        </Button>
      </td>
    </tr>
  )
}

function RenameForm({ channel, onDone }: { channel: Channel; onDone: () => void }) {
  const { t } = useTranslation(['notifications', 'common'])
  const rename = useRenameChannel()
  const [name, setName] = useState(channel.name)
  const id = useId()
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const next = name.trim()
    if (!next || next === channel.name) return onDone()
    rename.mutate({ id: channel.id, name: next }, { onSuccess: onDone })
  }
  return (
    <form onSubmit={submit} className={s.rename}>
      <label htmlFor={id} className={st.srOnly}>
        {t('channels.nameLabel')}
      </label>
      <input
        id={id}
        autoFocus
        maxLength={100}
        autoComplete="off"
        value={name}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Escape') onDone()
        }}
        aria-invalid={!!rename.error || undefined}
      />
      <Button type="submit" size="sm" variant="primary" disabled={rename.isPending}>
        {t('common:actions.save')}
      </Button>
      <Button size="sm" onClick={onDone}>
        {t('common:actions.cancel')}
      </Button>
      {rename.error && (
        <p role="alert" className={st.error}>
          {errorMessage(rename.error)}
        </p>
      )}
    </form>
  )
}
