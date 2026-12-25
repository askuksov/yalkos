import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useBlocker } from 'react-router'

import { errorMessage, request } from '../../api/client'
import { UpdateIssueMutation } from '../issues/fragments'
import { Button } from '../../ui/Button'
import { Dialog } from '../../ui/Dialog'
import { useToast } from '../../ui/useToast'
import s from './issue-page.module.css'
import { MarkdownEditor } from '../markdown/MarkdownEditor'
import { Markdown } from './Markdown'
import { RemoteChangeBar } from './RemoteChangeBar'
import type { PageIssue } from './types'
import { useRemoteChange } from './useRemoteChange'

type Props = {
  issue: PageIssue
  readOnly: boolean
  editing: boolean
  setEditing: (v: boolean) => void
}

/**
 * Rendered Markdown; Edit (or E) opens a textarea with Write / Preview.
 * Cmd/Ctrl+Enter saves, Esc cancels and asks first when the text changed;
 * leaving the page with unsaved text asks too.
 */
export function IssueDescription({ issue, readOnly, editing, setEditing }: Props) {
  const { t } = useTranslation('issue')
  const qc = useQueryClient()
  const toast = useToast()
  const [draft, setDraft] = useState(issue.description)
  const [asking, setAsking] = useState(false)
  const [uploading, setUploading] = useState(false)
  const dirty = editing && draft !== issue.description
  const remote = useRemoteChange({ issueId: issue.id, value: issue.description, active: editing, draft, setDraft })

  const save = useMutation({
    mutationFn: () => request(UpdateIssueMutation, { id: issue.id, input: { description: draft } }),
    onSuccess: () => {
      setEditing(false)
      void qc.invalidateQueries({ queryKey: ['issue'] })
      void qc.invalidateQueries({ queryKey: ['history'] })
      // Uploads pasted while editing join the issue on save.
      void qc.invalidateQueries({ queryKey: ['attachments', issue.id] })
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
  })

  const blocker = useBlocker(({ currentLocation, nextLocation }) => dirty && currentLocation.pathname !== nextLocation.pathname)

  useEffect(() => {
    if (!dirty) return
    const onUnload = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', onUnload)
    return () => window.removeEventListener('beforeunload', onUnload)
  }, [dirty])

  const start = () => setEditing(true)
  const cancel = () => (dirty ? setAsking(true) : setEditing(false))
  const discard = () => {
    setAsking(false)
    setEditing(false)
    if (blocker.state === 'blocked') blocker.proceed()
  }
  const keep = () => {
    setAsking(false)
    if (blocker.state === 'blocked') blocker.reset()
  }

  return (
    <section className={s.description} aria-label={t('description.label')}>
      {editing ? (
        <div className={s.editor}>
          {remote.conflict && (
            <RemoteChangeBar field="description" by={remote.by} theirs={issue.description} onUseTheirs={remote.useTheirs} />
          )}
          <MarkdownEditor
            label={t('description.label')}
            autoFocus
            rows={12}
            value={draft}
            onChange={setDraft}
            issueId={issue.id}
            projectId={issue.project.id}
            onBusyChange={setUploading}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                e.preventDefault()
                if (!uploading) save.mutate()
              } else if (e.key === 'Escape') {
                e.preventDefault()
                cancel()
              }
            }}
          />
          <div className={s.editorActions}>
            <Button size="sm" onClick={cancel}>
              {t('description.cancel')}
            </Button>
            <Button size="sm" variant="primary" disabled={save.isPending || uploading} onClick={() => save.mutate()}>
              {t('description.save')}
            </Button>
          </div>
        </div>
      ) : (
        <>
          {issue.description.trim() ? <Markdown source={issue.description} /> : <p className={s.muted}>{t('description.empty')}</p>}
          {!readOnly && (
            <Button size="sm" variant="ghost" onClick={start}>
              {t('description.edit')}
            </Button>
          )}
        </>
      )}
      <Dialog open={asking || blocker.state === 'blocked'} onClose={keep} title={t('discard.title')}>
        <p>{t('discard.body')}</p>
        <div className={s.dialogActions}>
          <Button onClick={keep}>{t('discard.keep')}</Button>
          <Button variant="danger" onClick={discard}>
            {t('discard.discard')}
          </Button>
        </div>
      </Dialog>
    </section>
  )
}
