import { Bell, BellRing, Copy, Link2, MoreHorizontal } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'

import { useFollow } from '../inbox/inbox'
import { useLastForeignChange } from '../../live/changes'
import { liveLabel, whenLabel } from '../../live/label'
import { Button } from '../../ui/Button'
import { Menu } from '../../ui/Menu'
import { useToast } from '../../ui/useToast'
import s from './issue-page.module.css'
import type { PageIssue } from './types'

type Props = {
  issue: PageIssue
  readOnly: boolean
  onCreateSubIssue: () => void
  onMove: () => void
  onDelete: () => void
}

function issueLink(identifier: string): string {
  return `${location.origin}/issue/${identifier}`
}

/** A clock that ticks every 30 s while `active`, so that "just now" ages. */
function useTick(active: boolean): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    const id = setInterval(() => setNow(Date.now()), 30_000)
    return () => clearInterval(id)
  }, [active])
  return now
}

/** Breadcrumb (project › parent › issue), copy buttons and the ⋯ menu. */
export function IssueHeader({ issue, readOnly, onCreateSubIssue, onMove, onDelete }: Props) {
  const { t } = useTranslation(['issue', 'common', 'notifications'])
  const toast = useToast()
  const follow = useFollow(issue)
  const change = useLastForeignChange(issue.id)
  const tick = useTick(change !== undefined)
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const [open, setOpen] = useState(false)
  const copy = (text: string) => {
    void navigator.clipboard?.writeText(text)
    toast.show(t('common:status.copied'))
  }
  return (
    <header className={s.header}>
      <nav aria-label={t('breadcrumb')} className={s.breadcrumb}>
        <Link to={`/p/${issue.project.key}`}>{issue.project.key}</Link>
        {issue.parent && (
          <>
            <span aria-hidden>›</span>
            <Link to={`/issue/${issue.parent.identifier}`}>{issue.parent.identifier}</Link>
          </>
        )}
        <span aria-hidden>›</span>
        <span aria-current="page">{issue.identifier}</span>
      </nav>
      {change && (
        <span className={s.updatedBy}>
          {t(change.name || change.via === 'web' ? 'live.updatedBy' : 'live.updated', { who: liveLabel(t, change), when: whenLabel(t, change.at, Math.max(tick, change.at)) })}
        </span>
      )}
      <span className={s.grow} />
      <Button
        size="sm"
        variant="ghost"
        icon={issue.viewerSubscribed ? <BellRing size={14} aria-hidden /> : <Bell size={14} aria-hidden />}
        className={s.follow}
        title={t(issue.viewerSubscribed ? 'notifications:follow.followingHint' : 'notifications:follow.followHint')}
        // A toggle button: the text stays "Follow" and the state is pressed or
        // not. While the change is on its way it keeps focus and ignores clicks.
        aria-pressed={issue.viewerSubscribed}
        aria-disabled={follow.isPending || undefined}
        onClick={() => {
          if (!follow.isPending) follow.mutate(!issue.viewerSubscribed)
        }}
      >
        {t('notifications:follow.follow')}
      </Button>
      <Button size="sm" variant="ghost" icon={<Copy size={14} aria-hidden />} onClick={() => copy(issue.identifier)}>
        {t('copyId')}
      </Button>
      <Button size="sm" variant="ghost" icon={<Link2 size={14} aria-hidden />} onClick={() => copy(issueLink(issue.identifier))}>
        {t('copyLink')}
      </Button>
      <Button ref={setAnchor} size="sm" variant="ghost" icon={<MoreHorizontal size={16} aria-hidden />} aria-label={t('more')} aria-haspopup="menu" onClick={() => setOpen(!open)} />
      <Menu
        anchor={anchor}
        open={open}
        onClose={() => setOpen(false)}
        label={t('more')}
        items={[
          { label: t('menu.copyIdentifier'), onSelect: () => copy(issue.identifier) },
          { label: t('menu.copyLink'), onSelect: () => copy(issueLink(issue.identifier)) },
          { label: t('menu.createSubIssue'), onSelect: onCreateSubIssue, disabled: readOnly },
          { label: t('menu.move'), onSelect: onMove, disabled: readOnly },
          { label: t('menu.delete'), onSelect: onDelete, danger: true, disabled: readOnly },
        ]}
      />
    </header>
  )
}
