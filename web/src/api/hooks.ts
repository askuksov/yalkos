import { useQuery } from '@tanstack/react-query'

import { request } from './client'
import { MembersQuery, ProjectQuery, ProjectsQuery, SetupStatusQuery, ViewerQuery } from './operations'

export function useViewer() {
  return useQuery({ queryKey: ['viewer'], queryFn: () => request(ViewerQuery), select: (d) => d.viewer })
}

/** Whether the server can send email (invites, password reset links). */
export function useEmailEnabled(): boolean {
  const status = useQuery({ queryKey: ['setupStatus'], queryFn: () => request(SetupStatusQuery) })
  return status.data?.setupStatus.emailEnabled === true
}

/** Whether the viewer manages projects, states and members. */
export function useIsAdmin(): boolean {
  const role = useViewer().data?.role
  return role === 'OWNER' || role === 'ADMIN'
}

export function useProjects({ includeArchived = false }: { includeArchived?: boolean } = {}) {
  return useQuery({
    queryKey: ['projects', { includeArchived }],
    queryFn: () => request(ProjectsQuery, { includeArchived }),
    select: (d) => d.projects.nodes,
  })
}

/** A project by UUID, key or former key. */
export function useProject(key: string | undefined) {
  return useQuery({
    queryKey: ['project', key],
    queryFn: () => request(ProjectQuery, { id: key ?? '' }),
    enabled: !!key,
    select: (d) => d.project,
  })
}

/** Workspace users. */
export function useMembers() {
  return useQuery({ queryKey: ['members'], queryFn: () => request(MembersQuery), select: (d) => d.members })
}

type WorkspaceUser = { id: string; name: string; role: string; disabled: boolean }

/**
 * The users who can see a project: in a private one its members, Owners and
 * Admins; in a workspace project, or without one, every workspace user.
 * project carries visibility and, for a private project, its members.
 */
function usersWhoSee<U extends WorkspaceUser>(users: U[], project: { visibility: string; members?: { id: string }[] } | undefined): U[] {
  if (project?.visibility !== 'PRIVATE') return users
  const members = new Set((project.members ?? []).map((m) => m.id))
  return users.filter((u) => u.role === 'OWNER' || u.role === 'ADMIN' || members.has(u.id))
}

/**
 * Workspace users who can see the project (UUID or key), for assignee and
 * mention pickers; undefined while loading (for a private project, until its
 * members load).
 */
export function useProjectUsers(projectId: string | null | undefined) {
  const users = useMembers().data
  const projects = useProjects({ includeArchived: true }).data
  const listed = projectId ? projects?.find((p) => p.id === projectId || p.key === projectId) : undefined
  const isPrivate = listed?.visibility === 'PRIVATE'
  // By key: the cache entry project pages already hold.
  const detail = useProject(isPrivate ? listed.key : undefined).data
  if (!users || (projectId && !projects)) return undefined
  if (!isPrivate) return users
  if (!detail) return undefined
  return usersWhoSee(users, detail)
}
