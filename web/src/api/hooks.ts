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
 * mention pickers; undefined while loading. A project missing from the loaded
 * list is looked up by itself, never taken for a workspace one. When its
 * visibility or members cannot be loaded, only Owners, Admins and the viewer
 * are offered: they can see it either way.
 */
export function useProjectUsers(projectId: string | null | undefined) {
  const users = useMembers().data
  const viewerId = useViewer().data?.id
  const projects = useProjects({ includeArchived: true })
  const listed = projectId ? projects.data?.find((p) => p.id === projectId || p.key === projectId) : undefined
  // Listed and private: by key, the cache entry project pages already hold.
  // Not listed (or no list): by the given ref.
  let lookup: string | undefined
  if (listed) lookup = listed.visibility === 'PRIVATE' ? listed.key : undefined
  else if (projectId && !projects.isPending) lookup = projectId
  const detail = useProject(lookup)
  if (!users) return undefined
  if (!projectId || (listed && listed.visibility !== 'PRIVATE')) return users
  if (detail.data) return usersWhoSee(users, detail.data)
  if (detail.isError || detail.data === null) return users.filter((u) => u.role === 'OWNER' || u.role === 'ADMIN' || u.id === viewerId)
  return undefined
}
