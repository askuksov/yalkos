import type { IconNode } from 'lucide-react'
import { useEffect, useSyncExternalStore } from 'react'
import { firstNames, loaders } from 'virtual:lucide-icons'

const nameRe = /^[a-z0-9]+(-[a-z0-9]+)*$/

type Bucket = Record<string, IconNode> | 'loading' | 'failed'
const buckets = new Map<number, Bucket>()
const listeners = new Set<() => void>()

/** The bucket that has the icon if there is one; -1 for text that cannot be a name. */
export function bucketOf(name: string): number {
  if (!nameRe.test(name)) return -1
  let lo = 0
  let hi = firstNames.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (firstNames[mid] <= name) lo = mid + 1
    else hi = mid
  }
  return lo - 1
}

function set(i: number, bucket: Bucket) {
  buckets.set(i, bucket)
  listeners.forEach((fn) => fn())
}

/** Lucide draws the shapes of an icon as a list, so React wants keys; they are not worth downloading. */
function withKeys(bucket: Record<string, IconNode>): Record<string, IconNode> {
  return Object.fromEntries(Object.entries(bucket).map(([name, node]) => [name, node.map(([tag, attrs], i) => [tag, { ...attrs, key: String(i) }])]))
}

/** Loads a bucket once; a browser remembers a failed module, so there is no retry. */
export function requestBucket(i: number): void {
  if (i < 0 || buckets.has(i)) return
  set(i, 'loading')
  loaders[i]().then(
    (m) => set(i, withKeys(m.default)),
    () => set(i, 'failed'),
  )
}

export function bucketFailed(i: number): boolean {
  return buckets.get(i) === 'failed'
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

function nodeOf(name: string | null): IconNode | 'loading' | null {
  const i = name === null ? -1 : bucketOf(name)
  if (name === null || i < 0) return null
  const bucket = buckets.get(i)
  if (bucket === undefined || bucket === 'loading') return 'loading'
  if (bucket === 'failed') return null
  return Object.hasOwn(bucket, name) ? bucket[name] : null
}

/** The drawing of an icon; null when the text is no icon or its bucket failed to load. */
export function useIconNode(name: string | null, { request = true }: { request?: boolean } = {}): IconNode | 'loading' | null {
  useEffect(() => {
    if (request && name !== null) requestBucket(bucketOf(name))
  }, [name, request])
  return useSyncExternalStore(subscribe, () => nodeOf(name))
}

/** Whether any of the buckets failed to load. */
export function useBucketsFailed(ids: number[]): boolean {
  return useSyncExternalStore(subscribe, () => ids.some(bucketFailed))
}
