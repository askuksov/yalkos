import { MoreHorizontal } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'

import { formatDateTime } from '../../lib/date'
import { Button } from '../../ui/Button'
import { Menu } from '../../ui/Menu'
import { useToast } from '../../ui/useToast'
import { agoLabel, eventLine, type InboxEntry, useMarkRead, useMarkUnread, useUnfollowFromInbox } from './inbox'
import s from './inbox.module.css'

type Props = { entry: InboxEntry; now: number }

/** One issue of the inbox: the newest event, how many came before it, when, and whether any is unread. */
export function InboxItem({ entry, now }: Props) {
  const { t } = useTranslation('notifications')
  const toast = useToast()
  const { issue, latest, unreadCount, count } = entry
  const markRead = useMarkRead()
  const markUnread = useMarkUnread()
  const unfollow = useUnfollowFromInbox(() => toast.show(t('follow.unfollowed', { identifier: issue.identifier })))
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const [open, setOpen] = useState(false)
  const unread = unreadCount > 0

  return (
    <li className={[s.row, unread ? s.unread : ''].join(' ')}>
      <Link
        to={`/issue/${issue.identifier}`}
        className={s.link}
        onClick={() => {
          if (unread) markRead.mutate(issue.id)
        }}
      >
        <span className={s.dotCell}>{unread && <span className={s.dot} role="img" aria-label={t('unread')} />}</span>
        <span className={s.body}>
          <span className={s.head}>
            <span className={s.identifier}>{issue.identifier}</span>
            <span className={s.title}>{issue.title}</span>
          </span>
          <span className={s.line}>
            <span className={s.event}>{eventLine(t, latest)}</span>
            {count > 1 && <span className={s.more}>{t('more', { count: count - 1 })}</span>}
          </span>
        </span>
        <time className={s.time} dateTime={latest.createdAt} title={formatDateTime(latest.createdAt)}>
          {agoLabel(t, latest.createdAt, now)}
        </time>
      </Link>
      <Button
        ref={setAnchor}
        size="sm"
        variant="ghost"
        className={s.menuButton}
        icon={<MoreHorizontal size={16} aria-hidden />}
        aria-label={t('rowMenu', { identifier: issue.identifier })}
        aria-haspopup="menu"
        onClick={() => setOpen(!open)}
      />
      <Menu
        anchor={anchor}
        open={open}
        onClose={() => setOpen(false)}
        label={t('rowMenu', { identifier: issue.identifier })}
        items={[
          { label: t('menu.markUnread'), onSelect: () => markUnread.mutate(issue.id), disabled: latest.readAt === null },
          { label: t('menu.unfollow'), onSelect: () => unfollow.mutate(issue.id) },
        ]}
      />
    </li>
  )
}
