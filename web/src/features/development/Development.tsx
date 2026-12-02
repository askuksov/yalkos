import { CircleCheck, CircleMinus, CircleX, GitBranch, GitCommitHorizontal, GitMerge, GitPullRequest, GitPullRequestClosed, GitPullRequestDraft, LoaderCircle } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { GitItemFieldsFragment } from '../../gql/graphql'
import { formatDateTime } from '../../lib/date'
import { Button } from '../../ui/Button'
import s from './development.module.css'
import { ExternalLink } from './ExternalLink'
import { gitRef } from './links'

const maxCommits = 10

function KindIcon({ item }: { item: GitItemFieldsFragment }) {
  if (item.kind === 'BRANCH') return <GitBranch size={14} aria-hidden />
  if (item.kind === 'COMMIT') return <GitCommitHorizontal size={14} aria-hidden />
  if (item.state === 'MERGED') return <GitMerge size={14} aria-hidden />
  if (item.state === 'CLOSED') return <GitPullRequestClosed size={14} aria-hidden />
  if (item.state === 'DRAFT') return <GitPullRequestDraft size={14} aria-hidden />
  return <GitPullRequest size={14} aria-hidden />
}

function CIIcon({ status }: { status: string }) {
  if (status === 'PASSED') return <CircleCheck size={14} aria-hidden />
  if (status === 'FAILED') return <CircleX size={14} aria-hidden />
  if (status === 'RUNNING' || status === 'QUEUED') return <LoaderCircle size={14} aria-hidden />
  return <CircleMinus size={14} aria-hidden />
}

/**
 * The branches, commits and pull requests that mention the page's issue or
 * milestone: pull requests, then branches, then commits (the server's order),
 * each a link to the hosting. Nothing is rendered without links.
 */
export function Development({ items, titleId }: { items: GitItemFieldsFragment[]; titleId: string }) {
  const { t } = useTranslation('issue')
  const [allCommits, setAllCommits] = useState(false)
  if (items.length === 0) return null
  const commits = items.filter((i) => i.kind === 'COMMIT')
  const shown = allCommits ? items : items.filter((i) => i.kind !== 'COMMIT' || commits.indexOf(i) < maxCommits)
  const repos = new Set(items.map((i) => i.repository))
  return (
    <section className={s.block} aria-labelledby={titleId}>
      <h2 id={titleId} className={s.title}>
        {t('development.title')}
      </h2>
      <ul className={s.list}>
        {shown.map((i) => (
          <li key={i.id} className={s.row} data-kind={i.kind}>
            <span className={s.icon} data-state={i.state ?? undefined}>
              <KindIcon item={i} />
            </span>
            <ExternalLink href={i.url} className={s.name}>
              {i.kind === 'BRANCH' ? gitRef(i) : `${gitRef(i)} ${i.title}`}
            </ExternalLink>
            {i.kind === 'PULL_REQUEST' && i.state && <span className={s.meta}>{t(`development.state.${i.state}`)}</span>}
            {i.kind === 'COMMIT' && (
              <time className={s.meta} dateTime={i.at}>
                {formatDateTime(i.at)}
              </time>
            )}
            {i.ci && (
              <ExternalLink href={i.ci.url} label={t(`development.ci.${i.ci.status}`)} className={s.ci}>
                <span data-status={i.ci.status} title={t(`development.ci.${i.ci.status}`)}>
                  <CIIcon status={i.ci.status} />
                </span>
              </ExternalLink>
            )}
            {repos.size > 1 && <span className={s.repo}>{i.repository}</span>}
          </li>
        ))}
      </ul>
      {!allCommits && commits.length > maxCommits && (
        <Button size="sm" variant="ghost" onClick={() => setAllCommits(true)}>
          {t('development.showAll', { count: commits.length })}
        </Button>
      )}
    </section>
  )
}
