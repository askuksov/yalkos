/** A change as the server describes it: ids only, never contents. */
export type LiveEvent = {
  /** access: who can see which project changed; the server keeps it to itself, a tab treats it as a reset. */
  kind: 'issue' | 'comment' | 'label' | 'milestone' | 'state' | 'project' | 'attachment' | 'gitlink' | 'inbox' | 'access'
  action?: 'create' | 'update' | 'remove'
  /** Empty for inbox events, which have no entity of their own. */
  id: string
  projectIds?: string[]
  issueId?: string
  milestoneId?: string
  actorId?: string
  /** Set on inbox events: the only person they are meant for. */
  userId?: string
  actorName?: string
  /** Channel of the change: web, mcp, api, cli or a git provider. */
  via: string
  /** X-Yalkos-Client of the tab that made the change, when one did. */
  client?: string
  at: string
}

/**
 * What the live stream tells a tab: an event (with its stream id), a reset
 * (reload everything) or whether the stream is connected.
 */
export type LiveMessage = { type: 'event'; id: string; event: LiveEvent } | { type: 'reset' } | { type: 'status'; connected: boolean }
