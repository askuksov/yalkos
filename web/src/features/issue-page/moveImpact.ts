import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { errorMessage, request } from '../../api/client'
import { IssueMoveImpactQuery } from './operations'

export type MoveImpact = {
  /** Warning lines: who would be unassigned, how many followers would lose access; empty when nothing is lost. */
  warnings: string[]
  /** The error moving would get (a target the viewer cannot use), or null. */
  error: string | null
  /** The impact is known; confirming waits for it (a failed check leaves it false, as the move would fail the same way). */
  ready: boolean
}

/**
 * What moving the issue with its sub-issues into the project would take away,
 * as text for the confirm step. Asked again for every target and opening:
 * assignees and followers change.
 */
export function useMoveImpact(issueId: string, projectId: string | null): MoveImpact {
  const { t } = useTranslation('issue')
  const q = useQuery({
    queryKey: ['moveImpact', issueId, projectId],
    queryFn: () => request(IssueMoveImpactQuery, { issueId, projectId: projectId ?? '' }),
    enabled: !!projectId,
    select: (d) => d.issueMoveImpact,
    retry: false,
    gcTime: 0,
  })
  if (q.isError) return { warnings: [], error: errorMessage(q.error), ready: false }
  const impact = q.data
  if (!impact) return { warnings: [], error: null, ready: false }
  const warnings: string[] = []
  if (impact.unassigned.length > 0) warnings.push(t('move.unassignWarning', { names: impact.unassigned.map((u) => u.name) }))
  if (impact.followersLosingAccess > 0) warnings.push(t('move.followersWarning', { count: impact.followersLosingAccess }))
  return { warnings, error: null, ready: true }
}
