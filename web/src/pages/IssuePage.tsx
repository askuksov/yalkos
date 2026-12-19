import { useQuery, useQueryClient } from '@tanstack/react-query'
import { type DragEvent, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Navigate, useLocation, useNavigate, useParams } from 'react-router'

import { NotFound } from '../app/ProjectRoute'
import { useTitle } from '../app/useTitle'
import { GraphQLRequestError, request } from '../api/client'
import { Attachments } from '../features/issue-page/Attachments'
import { IssueDescription } from '../features/issue-page/IssueDescription'
import { IssueHeader } from '../features/issue-page/IssueHeader'
import { IssueProperties } from '../features/issue-page/IssueProperties'
import { IssueTitle } from '../features/issue-page/IssueTitle'
import s from '../features/issue-page/issue-page.module.css'
import { MoveIssueDialog } from '../features/issue-page/MoveIssueDialog'
import { IssuePageQuery } from '../features/issue-page/operations'
import { Development } from '../features/development/Development'
import { SubIssues } from '../features/issue-page/SubIssues'
import { Timeline } from '../features/issue-page/Timeline'
import { useAttach } from '../features/issue-page/useAttach'
import type { PageIssue, PropName } from '../features/issue-page/types'
import { usePageTarget, usePalette } from '../features/command/palette'
import { pushRecent } from '../features/command/recent'
import { useCreateDefaults, useCreateIssue } from '../features/issues/createIssue'
import { useDeleteIssues } from '../features/issues/deleteIssues'
import { useEscape, useHotkey } from '../lib/hotkeys'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { useToast } from '../ui/useToast'

export function IssuePage() {
  const { t } = useTranslation()
  const { identifier = '' } = useParams()
  const q = useQuery({ queryKey: ['issue', identifier], queryFn: () => request(IssuePageQuery, { id: identifier }) })
  if (q.error instanceof GraphQLRequestError && q.error.code === 'NOT_FOUND') return <NotFound what="issue" />
  if (q.error && !q.data) return <p role="alert" className={s.page}>{t('status.loadFailed')}</p>
  if (!q.data) return <p className={s.page}>{t('status.loading')}</p>
  const issue = q.data.issue
  if (issue.identifier !== identifier) return <Navigate replace to={`/issue/${issue.identifier}`} />
  return <IssueView key={issue.id} issue={issue} />
}

/** Back to where the user came from, or to the project when opened directly. */
function useBack(projectKey: string) {
  const navigate = useNavigate()
  return () => {
    const idx = (window.history.state as { idx?: number } | null)?.idx ?? 0
    if (idx > 0) navigate(-1)
    else navigate(`/p/${projectKey}`)
  }
}

type Frame = { top: number; left: number; width: number; height: number }

/** The visible box (client box, no scrollbar) of the nearest scrolling ancestor, or of the element itself. */
function visibleBox(el: HTMLElement): Frame {
  for (let p = el.parentElement; p; p = p.parentElement) {
    const { overflowY } = getComputedStyle(p)
    if (overflowY !== 'auto' && overflowY !== 'scroll') continue
    const r = p.getBoundingClientRect()
    return { top: r.top + p.clientTop, left: r.left + p.clientLeft, width: p.clientWidth, height: p.clientHeight }
  }
  const r = el.getBoundingClientRect()
  return { top: r.top, left: r.left, width: r.width, height: r.height }
}

function IssueView({ issue }: { issue: PageIssue }) {
  const top = useRef<HTMLDivElement>(null)
  // The shell's scroll area is shared with the list: start the issue at the
  // top, unless the link points at a comment (the timeline scrolls to it).
  // Only a new issue resets the scroll, not a change of the hash.
  const { hash } = useLocation()
  const scrolledFor = useRef('')
  useEffect(() => {
    if (scrolledFor.current === issue.id) return
    scrolledFor.current = issue.id
    if (hash.startsWith('#comment-')) return
    const main = top.current?.closest('main')
    if (main) main.scrollTop = 0
  }, [issue.id, hash])
  const { t } = useTranslation(['issue', 'common'])
  const qc = useQueryClient()
  const toast = useToast()
  const back = useBack(issue.project.key)
  const { openCreateIssue } = useCreateIssue()
  const readOnly = !!issue.project.archivedAt
  const [editing, setEditing] = useState(false)
  const [prop, setProp] = useState<PropName | null>(null)
  const [moving, setMoving] = useState(false)
  const [deleting, setDeleting] = useState(false)
  // The drop frame's box, measured when the highlight turns on; null while the highlight is off.
  const [dropFrame, setDropFrame] = useState<Frame | null>(null)
  const dragOver = dropFrame !== null
  const lastEntered = useRef<EventTarget | null>(null)
  const clearDragOver = () => {
    lastEntered.current = null
    setDropFrame(null)
  }
  const attach = useAttach(issue.id)
  const hasFiles = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes('Files')
  useTitle(t('docTitle', { identifier: issue.identifier, title: issue.title }))
  useCreateDefaults(readOnly ? null : { projectId: issue.project.id, parentId: issue.id, parentIdentifier: issue.identifier })

  const palette = usePalette()
  const target = { id: issue.id, identifier: issue.identifier, projectId: issue.project.id, projectKey: issue.project.key, title: issue.title }
  usePageTarget(readOnly ? null : [target])
  useEffect(() => pushRecent({ id: issue.id, identifier: issue.identifier, projectId: issue.project.id, projectKey: issue.project.key, title: issue.title }), [issue.id, issue.identifier, issue.project.id, issue.project.key, issue.title])

  const busy = editing || prop !== null || moving || deleting
  useHotkey('e', () => setEditing(true), { enabled: !readOnly && !busy })
  // S/A/P/T/L/M open the matching palette page for this issue.
  useHotkey('s', () => palette.open('state', [target]), { enabled: !readOnly && !busy })
  useHotkey('a', () => palette.open('assignee', [target]), { enabled: !readOnly && !busy })
  useHotkey('p', () => palette.open('priority', [target]), { enabled: !readOnly && !busy })
  useHotkey('t', () => palette.open('type', [target]), { enabled: !readOnly && !busy })
  useHotkey('l', () => palette.open('labels', [target]), { enabled: !readOnly && !busy })
  useHotkey('m', () => palette.open('milestone', [target]), { enabled: !readOnly && !busy })
  useEscape(back, !busy)

  const remove = useDeleteIssues({
    onSuccess: () => {
      setDeleting(false)
      toast.show(t('delete.done'))
      qc.removeQueries({ queryKey: ['issue', issue.identifier] })
      back()
    },
  })

  return (
    <div
      ref={top}
      className={[s.page, dragOver ? s.dragOver : ''].join(' ')}
      // Files dropped anywhere on the page attach to the issue (the editors take their own drops).
      data-drop-zone
      onDragOver={(e) => {
        // An editor that took the drag shows its own highlight.
        if (e.defaultPrevented) return clearDragOver()
        if (readOnly || !hasFiles(e)) return
        e.preventDefault()
        if (!dragOver) setDropFrame(visibleBox(e.currentTarget))
      }}
      onDragEnter={(e) => {
        lastEntered.current = e.target
      }}
      onDragLeave={(e) => {
        // Safari reports no related target on dragleave, so use the element entered last (dragenter on the new element
        // fires before dragleave on the old one); if that is the element being left, the drag left the window or was cancelled.
        const to = e.relatedTarget ?? lastEntered.current
        if (to instanceof Node && to !== e.target && e.currentTarget.contains(to)) return
        clearDragOver()
      }}
      onDrop={(e) => {
        clearDragOver()
        if (readOnly || e.defaultPrevented || !hasFiles(e)) return
        e.preventDefault()
        attach(Array.from(e.dataTransfer.files))
      }}
    >
      {dropFrame && <div className={s.dropFrame} style={dropFrame} data-drop-frame aria-hidden="true" />}
      <IssueHeader
        issue={issue}
        readOnly={readOnly}
        onCreateSubIssue={() => openCreateIssue({ projectId: issue.project.id, parentId: issue.id, parentIdentifier: issue.identifier })}
        onMove={() => setMoving(true)}
        onDelete={() => setDeleting(true)}
      />
      {readOnly && (
        <div className={s.banner} role="status">
          {t('archived')}
        </div>
      )}
      <div className={s.layout}>
        {/* The shell already renders <main>: one main landmark per page. */}
        <div className={s.main}>
          <IssueTitle issue={issue} readOnly={readOnly} />
          <IssueDescription issue={issue} readOnly={readOnly} editing={editing} setEditing={setEditing} />
          <Attachments issueId={issue.id} readOnly={readOnly} />
          <SubIssues issue={issue} readOnly={readOnly} />
          <Development items={issue.development} titleId="development-title" />
          <Timeline issue={issue} readOnly={readOnly} />
        </div>
        <IssueProperties issue={issue} readOnly={readOnly} open={prop} setOpen={setProp} onMove={() => setMoving(true)} />
      </div>
      <MoveIssueDialog issue={issue} open={moving} onClose={() => setMoving(false)} />
      <Dialog open={deleting} onClose={() => setDeleting(false)} title={t('delete.title')}>
        <p>{t('delete.body', { identifier: issue.identifier })}</p>
        <div className={s.dialogActions}>
          <Button onClick={() => setDeleting(false)}>{t('common:actions.cancel')}</Button>
          <Button variant="danger" disabled={remove.isPending} onClick={() => remove.run([issue.id])}>
            {t('delete.submit')}
          </Button>
        </div>
      </Dialog>
    </div>
  )
}
