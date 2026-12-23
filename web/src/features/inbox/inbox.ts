import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { TFunction } from 'i18next'

import { errorMessage, request } from '../../api/client'
import {
  InboxQuery,
  InboxUnreadCountQuery,
  MarkAllInboxReadMutation,
  MarkInboxReadMutation,
  MarkInboxUnreadMutation,
  SubscribeToIssueMutation,
  UnsubscribeFromIssueMutation,
} from '../../api/operations'
import type { InboxQuery as InboxData } from '../../gql/graphql'
import { ageOf, formatDateTime } from '../../lib/date'
import { useToast } from '../../ui/useToast'

export type InboxEntry = InboxData['inbox']['nodes'][number]
type Latest = InboxEntry['latest']

const pageSize = 50

/** Issues with unread notifications; the live stream refreshes it on `inbox` events. */
export function useInboxCount() {
  return useQuery({
    queryKey: ['inboxCount'],
    queryFn: () => request(InboxUnreadCountQuery),
    select: (d) => d.inboxUnreadCount,
  })
}

/** The inbox, newest first, a page at a time. */
export function useInbox(unreadOnly: boolean) {
  return useInfiniteQuery({
    queryKey: ['inbox', unreadOnly],
    queryFn: ({ pageParam }) => request(InboxQuery, { first: pageSize, after: pageParam, unreadOnly }),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => (last.inbox.pageInfo.hasNextPage ? last.inbox.pageInfo.endCursor : null),
  })
}

/** Mutations of the inbox: each refreshes the list and the count; a failure shows a toast. */
function useInboxMutation<V>(run: (vars: V) => Promise<unknown>, done?: (vars: V) => void) {
  const qc = useQueryClient()
  const toast = useToast()
  return useMutation({
    mutationFn: run,
    onSuccess: (_data, vars) => {
      void qc.invalidateQueries({ queryKey: ['inbox'] })
      void qc.invalidateQueries({ queryKey: ['inboxCount'] })
      done?.(vars)
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
  })
}

export function useMarkRead() {
  return useInboxMutation((issueId: string) => request(MarkInboxReadMutation, { issueId }))
}

export function useMarkUnread() {
  return useInboxMutation((issueId: string) => request(MarkInboxUnreadMutation, { issueId }))
}

export function useMarkAllRead() {
  return useInboxMutation<void>(() => request(MarkAllInboxReadMutation))
}

/** Unfollows an issue from the inbox; an open issue page shows the new state. */
export function useUnfollowFromInbox(onDone: (issueId: string) => void) {
  const qc = useQueryClient()
  return useInboxMutation(
    (issueId: string) => request(UnsubscribeFromIssueMutation, { issueId }),
    (issueId) => {
      void qc.invalidateQueries({ queryKey: ['issue'] })
      onDone(issueId)
    },
  )
}

/** Follow or unfollow from the issue page; the page shows the answer at once. */
export function useFollow(issue: { id: string; identifier: string }) {
  const qc = useQueryClient()
  const toast = useToast()
  return useMutation({
    mutationFn: async (follow: boolean) => {
      const res = follow ? await request(SubscribeToIssueMutation, { issueId: issue.id }) : await request(UnsubscribeFromIssueMutation, { issueId: issue.id })
      return 'subscribeToIssue' in res ? res.subscribeToIssue : res.unsubscribeFromIssue
    },
    onSuccess: ({ viewerSubscribed }) => {
      qc.setQueryData<{ issue: object }>(['issue', issue.identifier], (old) => (old ? { ...old, issue: { ...old.issue, viewerSubscribed } } : old))
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
  })
}

/** The words of one event, the same as the digests that leave the app: "Bob via MCP changed state Todo → In Progress". */
export function eventLine(t: TFunction<'notifications'>, n: Latest): string {
  const name = n.actor?.name.trim() || t('line.someone')
  const actor = n.via === 'mcp' || n.via === 'api' || n.via === 'cli' ? t(`line.via.${n.via}`, { actor: name }) : name
  const vars = {
    actor,
    from: n.fromState ?? '',
    to: n.toState ?? '',
    date: n.dueDate ?? '',
    excerpt: (n.excerpt ?? '').split(/\s+/).filter(Boolean).join(' '),
  }
  switch (n.kind) {
    case 'ASSIGNED':
      return t('line.assigned', vars)
    case 'UNASSIGNED':
      return t('line.unassigned', vars)
    case 'MENTIONED':
      return t('line.mentioned', vars)
    case 'COMMENT':
      // A comment of only an image or code has no text to quote.
      return vars.excerpt ? t('line.comment', vars) : t('line.commentNoExcerpt', vars)
    case 'STATE':
      return t('line.state', vars)
    case 'DUE_SOON':
      return n.dueDate ? t('line.dueSoon', vars) : t('line.dueSoonNoDate')
    case 'OVERDUE':
      return n.dueDate ? t('line.overdue', vars) : t('line.overdueNoDate')
  }
}

/** How long ago: "just now", "2 min ago", "3 h ago", "4 d ago", then the date. */
export function agoLabel(t: TFunction<'notifications'>, iso: string, now: number): string {
  const at = new Date(iso).getTime()
  const age = ageOf(at, now)
  switch (age.unit) {
    case 'now':
      return t('when.now')
    case 'minute':
      return t('when.minutes', { count: age.n })
    case 'hour':
      return t('when.hours', { count: age.n })
    default:
      return age.n < 7 ? t('when.days', { count: age.n }) : formatDateTime(iso).slice(0, 10)
  }
}
