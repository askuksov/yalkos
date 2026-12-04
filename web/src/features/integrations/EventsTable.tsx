import { ChevronDown, ChevronRight } from 'lucide-react'
import { Fragment, useState } from 'react'
import { useTranslation } from 'react-i18next'

import st from '../../app/settings.module.css'
import type { GitConnectionQuery } from '../../gql/graphql'
import { formatDateTime } from '../../lib/date'
import { Button } from '../../ui/Button'
import w from '../webhooks/webhooks.module.css'
import s from './integrations.module.css'

type GitEventRow = GitConnectionQuery['gitConnection']['events'][number]

/** The event log, newest first; an ignored row shows why, a row expands to the error and the event id, a failed one can be processed again. */
export function EventsTable({ events, reprocessing, onReprocess }: {
  events: GitEventRow[]
  reprocessing: string | null
  onReprocess: (id: string) => void
}) {
  const { t } = useTranslation('integrations')
  const [open, setOpen] = useState<Set<string>>(new Set())
  const toggle = (id: string) =>
    setOpen((cur) => {
      const next = new Set(cur)
      if (!next.delete(id)) next.add(id)
      return next
    })
  if (events.length === 0) return <p className={st.muted}>{t('events.empty')}</p>
  return (
    <table className={st.table} aria-label={t('events.title')}>
      <thead>
        <tr>
          <th />
          <th>{t('events.time')}</th>
          <th>{t('events.repository')}</th>
          <th>{t('events.event')}</th>
          <th>{t('events.result')}</th>
          <th>
            <span className={st.srOnly}>{t('events.reprocess')}</span>
          </th>
        </tr>
      </thead>
      <tbody>
        {events.map((e) => {
          const expanded = open.has(e.id)
          return (
            <Fragment key={e.id}>
              <tr>
                <td>
                  <button
                    type="button"
                    className={w.toggleBtn}
                    aria-expanded={expanded}
                    aria-label={expanded ? t('events.hideDetails') : t('events.showDetails')}
                    onClick={() => toggle(e.id)}
                  >
                    {expanded ? <ChevronDown size={14} aria-hidden /> : <ChevronRight size={14} aria-hidden />}
                  </button>
                </td>
                <td className={st.num}>{formatDateTime(e.receivedAt)}</td>
                <td>{e.repository ?? t('events.none')}</td>
                <td>{e.event}</td>
                <td>
                  <span className={s.chip} data-status={e.status}>
                    {e.status === 'IGNORED' && e.error
                      ? t('events.ignoredWithReason', { status: t('status.IGNORED'), reason: e.error })
                      : t(`status.${e.status}`)}
                  </span>
                </td>
                <td>
                  {e.status === 'FAILED' && (
                    <Button size="sm" disabled={reprocessing === e.id} onClick={() => onReprocess(e.id)}>
                      {t('events.reprocess')}
                    </Button>
                  )}
                </td>
              </tr>
              {expanded && (
                <tr className={w.details}>
                  <td colSpan={6}>
                    <dl>
                      <dt>{t('events.error')}</dt>
                      <dd>{e.error ?? t('events.noError')}</dd>
                      <dt>{t('events.id')}</dt>
                      <dd>
                        <code>{e.id}</code>
                      </dd>
                    </dl>
                  </td>
                </tr>
              )}
            </Fragment>
          )
        })}
      </tbody>
    </table>
  )
}
