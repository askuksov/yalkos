import { type FormEvent, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import st from '../../app/settings.module.css'
import { Button } from '../../ui/Button'
import { useCopy } from '../../lib/clipboard'
import { channelErrorMessage, emptyChannel, errorField, formKinds, kindFields, type NewChannel, useCreateChannel } from './notifications'
import s from './notifications.module.css'

/** Adds a Discord, ntfy, Slack-compatible or webhook channel; a webhook's signing secret is shown once. */
export function ChannelForm({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation(['notifications', 'common'])
  const create = useCreateChannel()
  const [values, setValues] = useState<NewChannel>(emptyChannel)
  const [errors, setErrors] = useState<Record<string, string>>({})
  // The signing secret of the webhook just added; gone once dismissed.
  const [secret, setSecret] = useState('')
  const { copy, failed } = useCopy()
  const ids = { kind: useId(), name: useId(), url: useId(), server: useId(), topic: useId(), token: useId() }
  const set = <K extends keyof NewChannel>(k: K, v: NewChannel[K]) => setValues({ ...values, [k]: v })
  const fields = kindFields[values.kind]
  // The kinds with an address field; ntfy has server and topic instead.
  const urlKind = values.kind === 'NTFY' ? 'WEBHOOK' : values.kind

  const submit = (e: FormEvent) => {
    e.preventDefault()
    setErrors({})
    create.mutate(values, {
      onSuccess: (d) => {
        if (d.createNotificationChannel.secret) setSecret(d.createNotificationChannel.secret)
        else onClose()
      },
      onError: (err) => setErrors({ [errorField(err)]: channelErrorMessage(err) }),
    })
  }
  const err = (k: string) =>
    errors[k] && (
      <p role="alert" className={st.error}>
        {errors[k]}
      </p>
    )

  if (secret) {
    return (
      <section className={st.banner} data-stack="">
        <p>
          <strong>{t('secret.once')}</strong> {t('secret.body')}
        </p>
        <div className={st.inlineRow}>
          <code>{secret}</code>
          <Button size="sm" aria-label={t('secret.copy')} onClick={() => void copy(secret)}>
            {t('common:actions.copy')}
          </Button>
          <Button
            size="sm"
            onClick={() => {
              setSecret('')
              create.reset()
              onClose()
            }}
          >
            {t('common:actions.done')}
          </Button>
          {failed && <span role="status">{t('common:status.copyFailed')}</span>}
        </div>
      </section>
    )
  }

  return (
    <form onSubmit={submit} className={st.section}>
      <div className={s.form}>
        <label htmlFor={ids.kind}>{t('form.kind')}</label>
        <div className={s.field}>
          <select id={ids.kind} value={values.kind} onChange={(e) => set('kind', e.target.value as NewChannel['kind'])}>
            {formKinds.map((k) => (
              <option key={k} value={k}>
                {t(`kinds.${k}`)}
              </option>
            ))}
          </select>
          {err('kind')}
        </div>
        <label htmlFor={ids.name}>{t('form.name')}</label>
        <div className={s.field}>
          <input
            id={ids.name}
            maxLength={100}
            autoComplete="off"
            placeholder={t(`kinds.${values.kind}`)}
            value={values.name}
            onChange={(e) => set('name', e.target.value)}
            aria-invalid={!!errors.name || undefined}
          />
          {err('name')}
        </div>
        {fields.includes('url') && (
          <>
            <label htmlFor={ids.url}>{t(`form.url.${urlKind}`)}</label>
            <div className={s.field}>
              <input
                id={ids.url}
                inputMode="url"
                autoComplete="off"
                required
                placeholder="https://"
                value={values.url}
                onChange={(e) => set('url', e.target.value)}
                aria-invalid={!!errors.url || undefined}
              />
              <p className={st.hint}>{t(`form.urlHint.${urlKind}`)}</p>
              {err('url')}
            </div>
          </>
        )}
        {fields.includes('server') && (
          <>
            <label htmlFor={ids.server}>{t('form.server')}</label>
            <div className={s.field}>
              <input
                id={ids.server}
                inputMode="url"
                autoComplete="off"
                placeholder="https://ntfy.sh"
                value={values.server}
                onChange={(e) => set('server', e.target.value)}
                aria-invalid={!!errors.server || undefined}
              />
              {err('server')}
            </div>
            <label htmlFor={ids.topic}>{t('form.topic')}</label>
            <div className={s.field}>
              <input
                id={ids.topic}
                autoComplete="off"
                required
                value={values.topic}
                onChange={(e) => set('topic', e.target.value)}
                aria-invalid={!!errors.topic || undefined}
              />
              <p className={st.hint}>{t('form.topicHint')}</p>
              {err('topic')}
            </div>
            <label htmlFor={ids.token}>{t('form.token')}</label>
            <div className={s.field}>
              <input
                id={ids.token}
                type="password"
                autoComplete="off"
                value={values.token}
                onChange={(e) => set('token', e.target.value)}
                aria-invalid={!!errors.token || undefined}
              />
              {err('token')}
            </div>
          </>
        )}
      </div>
      {err('form')}
      <div className={st.actions}>
        {/* Closing while the channel is created would lose a webhook's one-time secret. */}
        <Button
          disabled={create.isPending}
          onClick={() => {
            create.reset()
            onClose()
          }}
        >
          {t('common:actions.cancel')}
        </Button>
        <Button type="submit" variant="primary" disabled={create.isPending}>
          {t('form.add')}
        </Button>
      </div>
    </form>
  )
}
