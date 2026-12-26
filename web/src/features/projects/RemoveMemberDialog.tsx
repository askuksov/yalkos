import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorMessage, request } from '../../api/client'
import { Button } from '../../ui/Button'
import { Dialog } from '../../ui/Dialog'
import { useToast } from '../../ui/useToast'
import { ProjectRemovalImpactQuery, RemoveProjectMemberMutation } from './operations'
import s from './projects.module.css'

type Project = { id: string; name: string }
type User = { id: string; name: string }

type Props = {
  project: Project
  /** Whom to remove; null keeps the dialog closed. */
  user: User | null
  /** The user is the viewer: leaving, not removing. */
  self: boolean
  /** Closes the dialog of user: on cancel, or when their removal is done. */
  onClose: (user: User) => void
  /** After the server removed the user. */
  onRemoved: (user: User) => void
}

/**
 * Confirms removing a member of a private project (or leaving it), with what
 * it takes away: whether the user loses access and how many of their issues
 * are unassigned.
 */
export function RemoveMemberDialog({ project, user, self, onClose, onRemoved }: Props) {
  const { t } = useTranslation('projects')
  let title = ''
  if (user) title = self ? t('members.leaveTitle', { name: project.name }) : t('members.removeTitle', { name: user.name })
  return (
    <Dialog open={!!user} onClose={() => user && onClose(user)} title={title}>
      {user && <ConfirmRemoval project={project} user={user} self={self} onClose={onClose} onRemoved={onRemoved} />}
    </Dialog>
  )
}

// Numbers the openings of the confirmation: each one asks for its own counts.
let openings = 0

function ConfirmRemoval({ project, user, self, onClose, onRemoved }: Omit<Props, 'user'> & { user: User }) {
  const { t } = useTranslation(['projects', 'common'])
  const toast = useToast()
  const [opening] = useState(() => ++openings)
  const impact = useQuery({
    // Per opening: a request still running from an earlier opening is not reused.
    queryKey: ['removalImpact', project.id, user.id, opening],
    queryFn: () => request(ProjectRemovalImpactQuery, { id: project.id, userId: user.id }),
    // Counts change with membership and assignments: ask again on every opening.
    gcTime: 0,
  })
  const remove = useMutation({
    mutationFn: () => request(RemoveProjectMemberMutation, { projectId: project.id, userId: user.id }),
    // Runs also when this confirmation was canceled meanwhile: onClose(user)
    // closes only a dialog still showing this user.
    onSuccess: () => {
      onClose(user)
      onRemoved(user)
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
  })
  const counts = impact.data?.project.accessImpact
  let body
  if (impact.isError) body = <p role="alert" className={s.error}>{errorMessage(impact.error)}</p>
  else if (!counts) body = <p>{t('common:status.loading')}</p>
  else {
    body = (
      <>
        {counts.usersLosingAccess > 0 && <p>{self ? t('members.losesAccessSelf') : t('members.losesAccess', { name: user.name })}</p>}
        <p>{t('visibility.issuesUnassigned', { count: counts.issuesUnassigned })}</p>
        {counts.milestonesLeadCleared > 0 && <p>{t('visibility.milestonesLeadCleared', { count: counts.milestonesLeadCleared })}</p>}
      </>
    )
  }
  return (
    <>
      {body}
      <div className={s.actions}>
        <Button onClick={() => onClose(user)}>{t('common:actions.cancel')}</Button>
        <Button variant="danger" disabled={!counts || remove.isPending} onClick={() => remove.mutate()}>
          {self ? t('members.leave') : t('members.remove')}
        </Button>
      </div>
    </>
  )
}
