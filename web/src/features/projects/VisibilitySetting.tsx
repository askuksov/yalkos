import { useMutation, useQuery } from '@tanstack/react-query'
import { Lock } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { CurrentProject } from '../../app/projectContext'
import { errorMessage, request } from '../../api/client'
import type { ProjectVisibility } from '../../gql/graphql'
import { Button } from '../../ui/Button'
import { Dialog } from '../../ui/Dialog'
import { useToast } from '../../ui/useToast'
import { ProjectAccessImpactQuery, UpdateProjectMutation } from './operations'
import s from './projects.module.css'
import { useInvalidateProjects } from './useInvalidateProjects'

const options = ['WORKSPACE', 'PRIVATE'] as const satisfies readonly ProjectVisibility[]

/** The name of a visibility, with a lock before Private. */
function VisibilityName({ value }: { value: ProjectVisibility }) {
  const { t } = useTranslation('projects')
  return (
    <>
      {value === 'PRIVATE' && <Lock size={12} aria-hidden />}
      {t(value === 'PRIVATE' ? 'visibility.private' : 'visibility.workspace')}
    </>
  )
}

function hintKey(value: ProjectVisibility) {
  return value === 'PRIVATE' ? 'visibility.privateHint' : 'visibility.workspaceHint'
}

/** Workspace / Private radios with a hint under each; labelledBy names the group. */
export function VisibilityChoice({ value, onChange, labelledBy }: { value: ProjectVisibility; onChange: (v: ProjectVisibility) => void; labelledBy: string }) {
  const { t } = useTranslation('projects')
  const id = useId()
  return (
    <div role="radiogroup" aria-labelledby={labelledBy} className={s.field}>
      {options.map((v) => (
        <div key={v}>
          <label className={s.choice}>
            <input type="radio" name={id} value={v} checked={value === v} aria-describedby={`${id}-${v}`} onChange={() => onChange(v)} />
            <VisibilityName value={v} />
          </label>
          <p id={`${id}-${v}`} className={[s.hint, s.choiceHint].join(' ')}>
            {t(hintKey(v))}
          </p>
        </div>
      ))}
    </div>
  )
}

/**
 * Visibility row of the General settings grid: Owners and Admins pick a value and
 * confirm it in a dialog (turning private shows who loses access); others see it read-only.
 */
export function VisibilitySetting({ project, readOnly }: { project: CurrentProject; readOnly: boolean }) {
  const { t } = useTranslation('projects')
  const labelId = useId()
  const [target, setTarget] = useState<ProjectVisibility | null>(null)
  return (
    <>
      <span id={labelId}>{t('visibility.label')}</span>
      {readOnly ? (
        <div className={s.field}>
          <span className={s.choice}>
            <VisibilityName value={project.visibility} />
          </span>
          <p className={s.hint}>{t(hintKey(project.visibility))}</p>
        </div>
      ) : (
        <VisibilityChoice value={project.visibility} labelledBy={labelId} onChange={(v) => v !== project.visibility && setTarget(v)} />
      )}
      <Dialog
        open={!!target}
        onClose={() => setTarget(null)}
        title={t(target === 'PRIVATE' ? 'visibility.toPrivateTitle' : 'visibility.toWorkspaceTitle')}
      >
        {target && <ConfirmVisibility project={project} target={target} onClose={() => setTarget(null)} />}
      </Dialog>
    </>
  )
}

// Numbers the openings of the confirmation: each one asks for its own counts.
let openings = 0

function ConfirmVisibility({ project, target, onClose }: { project: CurrentProject; target: ProjectVisibility; onClose: () => void }) {
  const { t } = useTranslation(['projects', 'common'])
  const toast = useToast()
  const invalidate = useInvalidateProjects()
  const toPrivate = target === 'PRIVATE'
  const [opening] = useState(() => ++openings)
  const impact = useQuery({
    // Per opening: a request still running from an earlier opening is not reused.
    queryKey: ['accessImpact', project.id, target, opening],
    queryFn: () => request(ProjectAccessImpactQuery, { id: project.id, visibility: target }),
    enabled: toPrivate,
    // Counts change with membership and assignments: ask again on every opening.
    gcTime: 0,
  })
  const save = useMutation({
    mutationFn: () => request(UpdateProjectMutation, { id: project.id, input: { visibility: target } }),
    onSuccess: () => {
      toast.show(t('settings.saved'))
      onClose()
      void invalidate()
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
  })
  const counts = impact.data?.project.accessImpact
  let body
  if (!toPrivate) body = <p>{t('visibility.toWorkspaceBody')}</p>
  else if (impact.isError) body = <p role="alert" className={s.error}>{errorMessage(impact.error)}</p>
  else if (!counts) body = <p>{t('common:status.loading')}</p>
  else {
    body = (
      <>
        <p>{t('visibility.toPrivateBody', { count: counts.usersLosingAccess, issues: counts.issuesUnassigned })}</p>
        {/* Only when some lose their lead: most projects have none. */}
        {counts.milestonesLeadCleared > 0 && <p>{t('visibility.milestonesLeadCleared', { count: counts.milestonesLeadCleared })}</p>}
      </>
    )
  }
  return (
    <>
      {body}
      <div className={s.actions}>
        <Button onClick={onClose}>{t('common:actions.cancel')}</Button>
        <Button variant={toPrivate ? 'danger' : 'primary'} disabled={(toPrivate && !counts) || save.isPending} onClick={() => save.mutate()}>
          {t(toPrivate ? 'visibility.toPrivateConfirm' : 'visibility.toWorkspaceConfirm')}
        </Button>
      </div>
    </>
  )
}
