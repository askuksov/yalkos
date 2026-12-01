/** Lucide icons in lazy alphabetical buckets, made by web/lucideIcons.ts. */
declare module 'virtual:lucide-icons' {
  import type { IconNode } from 'lucide-react'

  /** The first icon name of every bucket, in order. */
  export const firstNames: string[]
  /** Loads a bucket: icons by name, old names included. */
  export const loaders: (() => Promise<{ default: Record<string, IconNode> }>)[]
  /** Loads the current names that can be stored, in order. */
  export const loadNames: () => Promise<{ default: string[] }>
}
