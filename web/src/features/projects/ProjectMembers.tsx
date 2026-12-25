import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router'

import type { CurrentProject } from '../../app/projectContext'
import { errorMessage, request } from '../../api/client'
import { useIsAdmin, useMembers, useViewer } from '../../api/hooks'
import { compareNames } from '../../i18n'
import { Avatar } from '../../ui/Avatar'
import { Button } from '../../ui/Button'
import { Popover } from '../../ui/Popover'
import { useToast } from '../../ui/useToast'
import { Picker } from '../../ui/Picker'
import { AddProjectMemberMutation, RemoveProjectMemberMutation } from './operations'
import s from './projects.module.css'
import { RemoveMemberDialog } from './RemoveMemberDialog'
import { useInvalidateProjects } from './useInvalidateProjects'

/**
 * Project members. Owners and Admins add and remove anyone; in a private
 * project every member adds others too. Everyone may leave; leaving or
 * removing someone from a private project asks first, since the user may
 * lose access and their issues there are unassigned. In an archived project
 * the list is read-only.
 */
export function ProjectMembers({ project }: { project: CurrentProject }) {
  const { t } = useTranslation(['projects', 'common'])
  const toast = useToast()
  const invalidate = useInvalidateProjects()
  const navigate = useNavigate()
  const users = useMembers().data ?? []
  const viewerId = useViewer().data?.id
  const isAdmin = useIsAdmin()
  const isPrivate = project.visibility === 'PRIVATE'
  const archived = Boolean(project.archivedAt)
  const canAdd = !archived && (isAdmin || isPrivate)
  const [removing, setRemoving] = useState<{ id: string; name: string } | null>(null)
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const [open, setOpen] = useState(false)
  const change = useMutation({
    mutationFn: async ({ userId, add }: { userId: string; add: boolean }) => {
      if (add) await request(AddProjectMemberMutation, { projectId: project.id, userId })
      else await request(RemoveProjectMemberMutation, { projectId: project.id, userId })
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
    onSettled: () => invalidate(),
  })
  const memberIds = new Set(project.members.map((m) => m.id))
  const remove = (m: { id: string; name: string }) => {
    if (isPrivate) setRemoving(m)
    else change.mutate({ userId: m.id, add: false })
  }
  const onRemoved = (user: { id: string }) => {
    // A member who left a private project no longer sees it: leave its pages first.
    if (user.id === viewerId && !isAdmin) navigate('/projects')
    void invalidate()
  }
  return (
    <section className={s.section} aria-labelledby="members-title">
      <h2 id="members-title">{t('members.title')}</h2>
      <ul className={s.list} aria-labelledby="members-title">
        {project.members.map((m) => {
          const self = m.id === viewerId
          return (
            <li key={m.id} className={s.item}>
              <Avatar id={m.id} name={m.name} decorative />
              <span className={s.name}>{self ? t('members.you', { name: m.name }) : m.name}</span>
              {!archived && self && (
                <Button size="sm" variant="ghost" disabled={change.isPending} onClick={() => remove(m)}>
                  {t('members.leave')}
                </Button>
              )}
              {!archived && !self && isAdmin && (
                <Button size="sm" variant="ghost" aria-label={t('members.removeOf', { name: m.name })} disabled={change.isPending} onClick={() => remove(m)}>
                  {t('members.remove')}
                </Button>
              )}
            </li>
          )
        })}
      </ul>
      {canAdd && (
        <div>
          <Button ref={setAnchor} size="sm" onClick={() => setOpen(!open)}>
            {t('members.add')}
          </Button>
          <Popover anchor={anchor} open={open} onClose={() => setOpen(false)}>
            <Picker
              items={users.filter((u) => !u.disabled && !memberIds.has(u.id)).sort((a, b) => compareNames(a.name, b.name))}
              getKey={(u) => u.id}
              getLabel={(u) => u.name}
              renderItem={(u) => (
                <>
                  <Avatar id={u.id} name={u.name} size={18} decorative />
                  <span>{u.name}</span>
                </>
              )}
              onClose={() => setOpen(false)}
              onSelect={(u) => {
                setOpen(false)
                change.mutate({ userId: u.id, add: true })
              }}
              placeholder={t('members.add')}
            />
          </Popover>
        </div>
      )}
      <RemoveMemberDialog
        project={project}
        user={removing}
        self={removing?.id === viewerId}
        onClose={(u) => setRemoving((cur) => (cur?.id === u.id ? null : cur))}
        onRemoved={onRemoved}
      />
    </section>
  )
}
