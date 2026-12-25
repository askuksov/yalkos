import type { TFunction } from 'i18next'

import { priorityKey } from '../../ui/priority'

export type HistoryEntry = {
  id: string
  action: string
  actor: { id: string; name: string } | null
  /** fromHidden/toHidden: the value was a project, state, milestone or issue the viewer cannot see (or the number in such a project); it is null then. */
  changes: { field: string; from: string | null; to: string | null; fromHidden?: boolean; toHidden?: boolean }[]
  /** Label, milestone, state and project (key) names as they were at the change; empty for older entries. Hidden ones carry no id and no name. */
  names: { id: string | null; name: string | null; type: boolean; hidden?: boolean }[]
  createdAt: string
}

export type DescribeContext = {
  t: TFunction<['issue', 'common']>
  viewerId?: string
  users: Map<string, string>
  states: Map<string, string>
  issues: Map<string, string>
  projects: Map<string, string>
  /** Issue number right before each entry (by entry id), for moves that keep the number. */
  numberAt?: Map<string, number>
  /** Label names; type marks labels of the type group. */
  labels?: Map<string, { name: string; type: boolean }>
  milestones?: Map<string, string>
}

/** Change values are JSON text; null when absent. */
function value(raw: string | null): unknown {
  if (raw === null) return null
  try {
    return JSON.parse(raw)
  } catch {
    return raw
  }
}

/** Name rule for history lines: the live name, else the one stored with the entry; an empty string counts as missing. */
function pick(id: unknown, live: (id: string) => string | undefined, stored: Map<string, { name: string | null }>): string {
  return typeof id === 'string' ? live(id) || stored.get(id)?.name || '' : ''
}

/** Fields that never get a line of their own. */
const hidden = new Set(['sortOrder', 'number', 'completedAt', 'canceledAt'])

/**
 * Human lines for one history entry (spec wording), one per shown field. A
 * project change is one move line that names the former identifier.
 */
export function describe(entry: HistoryEntry, ctx: DescribeContext): string[] {
  const { t } = ctx
  const actor = entry.actor?.name ?? t('activity.someone')
  if (entry.action === 'create') return [t('activity.created', { actor })]
  if (entry.action === 'delete') return [t('activity.deleted', { actor })]

  const byField = new Map(entry.changes.map((c) => [c.field, c]))
  const user = (id: unknown) => (typeof id === 'string' && ctx.users.get(id)) || t('activity.someone')
  const stored = new Map(entry.names.flatMap((n) => (n.id === null ? [] : [[n.id, n] as const])))
  // A hidden value (a project the viewer cannot see, or something of it) gets a placeholder instead of a name.
  const state = (id: unknown, masked?: boolean) => (masked ? t('activity.hiddenState') : pick(id, (x) => ctx.states.get(x), stored) || t('activity.deletedState'))
  const project = (id: unknown, masked?: boolean) => (masked ? t('activity.privateProject') : pick(id, (x) => ctx.projects.get(x), stored) || t('activity.unknownProject'))
  // A milestone of the current project by its live name, else as stored (deleted, or of a former project).
  const milestone = (id: unknown, masked?: boolean) => (masked ? t('activity.hiddenMilestone') : pick(id, (x) => ctx.milestones?.get(x), stored) || t('activity.unknownMilestone'))
  const lines: string[] = []
  const moved = byField.get('projectId')

  if (moved) {
    const from = project(value(moved.from), moved.fromHidden)
    const to = project(value(moved.to), moved.toHidden)
    if (moved.fromHidden) {
      // The number the issue had there is hidden with the project.
      lines.push(t('activity.movedFromHidden', { actor, from, to }))
    } else {
      const number = value(byField.get('number')?.from ?? null) ?? ctx.numberAt?.get(entry.id)
      lines.push(t('activity.moved', { actor, from, to, was: `${from}-${String(number ?? '?')}` }))
    }
  }
  for (const c of entry.changes) {
    if (hidden.has(c.field) || c.field === 'projectId') continue
    const from = value(c.from)
    const to = value(c.to)
    switch (c.field) {
      case 'title':
        lines.push(t('activity.renamed', { actor, title: String(to ?? '') }))
        break
      case 'description':
        lines.push(t('activity.description', { actor }))
        break
      case 'stateId':
        if (!moved) lines.push(t('activity.state', { actor, from: state(from, c.fromHidden), to: state(to, c.toHidden) }))
        break
      case 'priority':
        lines.push(to ? t('activity.priority', { actor, priority: t(`common:priority.${priorityKey(Number(to))}`) }) : t('activity.priorityRemoved', { actor }))
        break
      case 'assigneeId':
        if (to === null) lines.push(t('activity.unassigned', { actor, user: user(from) }))
        else if (entry.actor && to === entry.actor.id) lines.push(t('activity.assignedSelf', { actor }))
        else lines.push(t('activity.assigned', { actor, user: user(to) }))
        break
      case 'dueDate':
        lines.push(to ? t('activity.due', { actor, date: String(to) }) : t('activity.dueRemoved', { actor }))
        break
      case 'labelIds':
        lines.push(...labelLines(actor, from, to, stored, ctx))
        break
      case 'milestoneId':
        if (to || c.toHidden) lines.push(t('activity.milestone', { actor, name: milestone(to, c.toHidden) }))
        else lines.push(t('activity.milestoneRemoved', { actor, name: milestone(from, c.fromHidden) }))
        break
      case 'attachmentAdded':
        lines.push(t('activity.attached', { actor, name: fileName(to) }))
        break
      case 'attachmentDeleted':
        lines.push(t('activity.fileDeleted', { actor, name: fileName(from) }))
        break
      case 'commentDeleted':
        lines.push(t('activity.commentDeleted', { actor }))
        break
      case 'parentId':
        if (c.toHidden) lines.push(t('activity.parent', { actor, parent: t('activity.hiddenIssue') }))
        else if (to) lines.push(t('activity.parent', { actor, parent: (typeof to === 'string' && ctx.issues.get(to)) || t('activity.unknownIssue') }))
        else lines.push(t('activity.parentRemoved', { actor }))
        break
    }
  }
  return lines
}

function fileName(v: unknown): string {
  return v && typeof v === 'object' && typeof (v as { name?: unknown }).name === 'string' ? (v as { name: string }).name : ''
}

const ids = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])

/** Lines for a label set change: the type first (set/changed/removed), then added and removed labels. */
function labelLines(actor: string, from: unknown, to: unknown, stored: Map<string, HistoryEntry['names'][number]>, ctx: DescribeContext): string[] {
  const { t } = ctx
  const before = ids(from)
  const after = ids(to)
  const added = after.filter((x) => !before.includes(x))
  const removed = before.filter((x) => !after.includes(x))
  // A live label decides its name and type; a deleted one falls back to the entry's stored name.
  const name = (id: string) => pick(id, (x) => ctx.labels?.get(x)?.name, stored) || t('activity.unknownLabel')
  const isType = (id: string) => {
    const live = ctx.labels?.get(id)
    return live ? live.type : !!stored.get(id)?.type
  }
  const typeIn = added.find(isType)
  const typeOut = removed.find(isType)
  const lines: string[] = []
  if (typeIn && typeOut) lines.push(t('activity.typeChanged', { actor, from: name(typeOut), to: name(typeIn) }))
  else if (typeIn) lines.push(t('activity.typeSet', { actor, name: name(typeIn) }))
  else if (typeOut) lines.push(t('activity.typeRemoved', { actor, name: name(typeOut) }))
  for (const id of added) if (id !== typeIn) lines.push(t('activity.labelAdded', { actor, name: name(id) }))
  for (const id of removed) if (id !== typeOut) lines.push(t('activity.labelRemoved', { actor, name: name(id) }))
  return lines
}

/**
 * The issue's number before each entry, walking back from the current number:
 * an entry that changed the number had its "from" before it.
 */
export function numbersBefore(entries: HistoryEntry[], current: number): Map<string, number> {
  const out = new Map<string, number>()
  let n = current
  for (let i = entries.length - 1; i >= 0; i--) {
    const c = entries[i].changes.find((x) => x.field === 'number')
    const from = c ? value(c.from) : null
    if (typeof from === 'number') n = from
    out.set(entries[i].id, n)
  }
  return out
}

/** Ids an entry list refers to, for loading names. */
export function referencedIds(entries: HistoryEntry[], field: string): string[] {
  const out = new Set<string>()
  for (const e of entries) {
    if (e.action !== 'update') continue
    for (const c of e.changes) {
      if (c.field !== field) continue
      for (const v of [value(c.from), value(c.to)]) if (typeof v === 'string') out.add(v)
    }
  }
  return [...out]
}
