import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PageHeader } from '../../app/PageHeader'
import { Button } from '../../ui/Button'
import { InboxItem } from './InboxItem'
import { useInbox, useInboxCount, useMarkAllRead } from './inbox'
import s from './inbox.module.css'

/** Notifications about the issues the viewer follows, one row per issue, newest first. */
export function InboxPage() {
  const { t } = useTranslation(['notifications', 'common'])
  const [unreadOnly, setUnreadOnly] = useState(true)
  const q = useInbox(unreadOnly)
  const count = useInboxCount().data ?? 0
  const markAll = useMarkAllRead()
  // Relative times age while the page stays open.
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), 60_000)
    return () => clearInterval(id)
  }, [])
  const entries = q.data?.pages.flatMap((p) => p.inbox.nodes) ?? []

  return (
    <>
      <PageHeader title={t('title')}>
        <div role="group" aria-label={t('filter.label')} className={s.toggle}>
          <Button size="sm" variant={unreadOnly ? 'secondary' : 'ghost'} aria-pressed={unreadOnly} onClick={() => setUnreadOnly(true)}>
            {t('filter.unread')}
          </Button>
          <Button size="sm" variant={unreadOnly ? 'ghost' : 'secondary'} aria-pressed={!unreadOnly} onClick={() => setUnreadOnly(false)}>
            {t('filter.all')}
          </Button>
        </div>
        <Button size="sm" disabled={count === 0 || markAll.isPending} onClick={() => markAll.mutate()}>
          {t('markAllRead')}
        </Button>
      </PageHeader>
      <div className={s.content}>
        {q.isPending ? (
          <p className={s.status}>{t('common:status.loading')}</p>
        ) : q.error && !q.data ? (
          <p role="alert" className={s.status}>{t('common:status.loadFailed')}</p>
        ) : entries.length === 0 ? (
          <p className={s.status}>{t(unreadOnly ? 'empty.unread' : 'empty.all')}</p>
        ) : (
          <>
            <ul className={s.list}>
              {entries.map((e) => (
                <InboxItem key={e.issue.id} entry={e} now={now} />
              ))}
            </ul>
            {q.hasNextPage && (
              <Button className={s.showMore} size="sm" variant="ghost" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
                {t('common:actions.showMore')}
              </Button>
            )}
          </>
        )}
      </div>
    </>
  )
}
