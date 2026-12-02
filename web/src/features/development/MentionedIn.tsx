import { Fragment } from 'react'
import { useTranslation } from 'react-i18next'

import s from './development.module.css'
import { ExternalLink } from './ExternalLink'
import { gitRef } from './links'

type Mention = { id: string; kind: string; number?: number | null; sha?: string | null; branch?: string | null; url: string; title?: string }

/** "Mentioned in #70, 3f2a1c0": the git objects that link to a comment. */
export function MentionedIn({ items }: { items: Mention[] }) {
  const { t } = useTranslation('issue')
  if (items.length === 0) return null
  return (
    <p className={s.mentioned}>
      {t('comments.mentionedIn')}{' '}
      {items.map((m, n) => (
        <Fragment key={m.id}>
          {n > 0 && ', '}
          <ExternalLink href={m.url}>{gitRef({ ...m, title: m.title ?? '' })}</ExternalLink>
        </Fragment>
      ))}
    </p>
  )
}
