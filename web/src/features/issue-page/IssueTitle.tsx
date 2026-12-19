import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useIssueMutation } from '../../lib/issueCache'
import s from './issue-page.module.css'
import { RemoteChangeBar } from './RemoteChangeBar'
import type { PageIssue } from './types'
import { useRemoteChange } from './useRemoteChange'

/** Click to edit; Enter or leaving the field saves, Esc cancels. One line, 1–255 characters. */
export function IssueTitle({ issue, readOnly }: { issue: PageIssue; readOnly: boolean }) {
  const { t } = useTranslation('issue')
  const update = useIssueMutation()
  const [draft, setDraft] = useState<string | null>(null)
  const input = useRef<HTMLInputElement>(null)
  const remote = useRemoteChange({
    issueId: issue.id,
    value: issue.title,
    active: draft !== null,
    draft: draft ?? '',
    setDraft,
  })

  const save = () => {
    if (draft === null) return
    const title = draft.replace(/\s+/g, ' ').trim()
    setDraft(null)
    if (!title || title === issue.title) return
    update.mutate({ id: issue.id, input: { title }, optimistic: { title } })
  }

  if (draft !== null) {
    return (
      // Moving to the bar above keeps the edit open; leaving the block saves.
      <div
        className={s.titleEdit}
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget)) save()
        }}
      >
        {remote.conflict && (
          <RemoteChangeBar
            field="title"
            by={remote.by}
            theirs={issue.title}
            onUseTheirs={() => {
              remote.useTheirs()
              input.current?.focus()
            }}
          />
        )}
        <input
          ref={input}
          className={s.titleInput}
          aria-label={t('title.label')}
          autoFocus
          maxLength={255}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              save()
            } else if (e.key === 'Escape') {
              e.preventDefault()
              setDraft(null)
            }
          }}
        />
      </div>
    )
  }
  return readOnly ? (
    <h1 className={s.title}>{issue.title}</h1>
  ) : (
    <h1 className={s.title}>
      <button type="button" className={s.titleButton} title={t('title.edit')} onClick={() => setDraft(issue.title)}>
        {issue.title}
      </button>
    </h1>
  )
}
