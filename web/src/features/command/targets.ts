import type { IssueTarget } from './recent'

/** The one project all targets share, or null. */
export function sharedProject(targets: IssueTarget[]): string | null {
  const ids = new Set(targets.map((x) => x.projectId))
  return ids.size === 1 ? [...ids][0] : null
}

/**
 * Palette targets from rendered rows/cards (data-row-id, data-identifier, data-project-*).
 * One issue can be rendered twice (nested lists), so the first row per id wins.
 */
export function targetsFrom(rows: HTMLElement[]): IssueTarget[] {
  const seen = new Set<string>()
  return rows.flatMap((r) => {
    const id = r.dataset.rowId
    if (!id || !r.dataset.identifier || !r.dataset.projectId || seen.has(id)) return []
    seen.add(id)
    return [{ id, identifier: r.dataset.identifier, projectId: r.dataset.projectId, projectKey: r.dataset.projectKey }]
  })
}
