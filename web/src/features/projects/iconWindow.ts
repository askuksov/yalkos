/** Icons in a row. */
export const COLUMNS = 8
/** Width and height of a cell, in pixels. */
export const CELL = 32
/** Height of the visible part of the grid, in pixels. */
export const VIEW = 240
/** Rows rendered above and below the visible part. */
export const OVERSCAN = 2

/** The icons to render at a scroll position (to is exclusive) and the height of the whole grid. */
export function iconWindow(scrollTop: number, count: number): { from: number; to: number; height: number } {
  const height = Math.ceil(count / COLUMNS) * CELL
  const top = Math.min(scrollTop, Math.max(0, height - VIEW))
  const from = Math.max(0, Math.floor(top / CELL) - OVERSCAN) * COLUMNS
  const to = Math.min(count, (Math.ceil((top + VIEW) / CELL) + OVERSCAN) * COLUMNS)
  return { from, to, height }
}

/** The DOM id of a cell, for aria-activedescendant. */
export const optionId = (listId: string, index: number) => `${listId}-${index}`
