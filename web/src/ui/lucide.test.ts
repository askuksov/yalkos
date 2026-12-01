import { renderHook, waitFor } from '@testing-library/react'
import { firstNames, loaders, loadNames } from 'virtual:lucide-icons'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { bucketFailed, bucketOf, requestBucket, useBucketsFailed, useIconNode } from './lucide'

const broken = vi.hoisted(() => ({ names: new Set<string>(), calls: [] as string[] }))

// Real data; a bucket starting with a name in broken.names fails to load.
vi.mock('virtual:lucide-icons', async (orig) => {
  const actual = await orig<typeof import('virtual:lucide-icons')>()
  return {
    ...actual,
    loaders: actual.loaders.map((load, i) => () => {
      const first = actual.firstNames[i]
      broken.calls.push(first)
      return broken.names.has(first) ? Promise.reject(new Error('gone')) : load()
    }),
  }
})

beforeEach(() => {
  broken.calls.length = 0
})

describe('icon buckets', () => {
  it('finds the bucket of the first, last and middle names', () => {
    expect(bucketOf(firstNames[0])).toBe(0)
    firstNames.forEach((name, i) => expect(bucketOf(name)).toBe(i))
    expect(bucketOf('zzzz')).toBe(firstNames.length - 1)
  })

  it.each([':smile:', '', 'Rocket', '__proto__', '-rocket', '0'])('rejects %j, which cannot be an icon name', (text) => {
    expect(bucketOf(text)).toBe(-1)
  })

  it('every name is in its bucket', async () => {
    const buckets = await Promise.all(loaders.map((load) => load()))
    const names = buckets.flatMap((b, i) => Object.keys(b.default).map((name) => ({ name, i })))
    expect(names.filter(({ name, i }) => bucketOf(name) !== i)).toEqual([])
    expect(names.length).toBeGreaterThan(2000)
    expect(names.map((n) => n.name)).toEqual(expect.arrayContaining(['rocket', 'alarm-check']))
  })

  it('lists canonical names that fit the server limit', async () => {
    const names = (await loadNames()).default
    expect(names).toContain('rocket')
    expect(names).not.toContain('alarm-check')
    expect(names.filter((n) => n.length > 32)).toEqual([])
    expect(names).toEqual([...names].sort())
  })
})

describe('useIconNode', () => {
  it('loads the icon of a name', async () => {
    const { result } = renderHook(() => useIconNode('rocket'))
    expect(result.current).toBe('loading')
    await waitFor(() => expect(result.current).toBeInstanceOf(Array))
    expect(result.current).toEqual(expect.arrayContaining([['path', { d: 'M12 15v5s3.03-.55 4-2c1.08-1.62 0-5 0-5', key: '0' }]]))
  })

  it('loads the icon of an old name', async () => {
    const { result } = renderHook(() => useIconNode('alarm-check'))
    await waitFor(() => expect(result.current).toBeInstanceOf(Array))
  })

  it.each(['constructor', 'zzzz'])('has no icon for %s', async (name) => {
    const { result } = renderHook(() => useIconNode(name))
    await waitFor(() => expect(result.current).toBeNull())
  })

  it.each([null, ':smile:'])('knows at once that %s is no icon', (name) => {
    expect(renderHook(() => useIconNode(name)).result.current).toBeNull()
  })

  it('does not load the bucket unless asked to', async () => {
    const i = bucketOf('wallet')
    const { result } = renderHook(() => useIconNode('wallet', { request: false }))
    await Promise.resolve()
    expect(broken.calls).toEqual([])
    expect(result.current).toBe('loading')
    requestBucket(i)
    await waitFor(() => expect(result.current).toBeInstanceOf(Array))
  })

  it('a failed bucket is asked once and ends null', async () => {
    const i = bucketOf('badge')
    broken.names.add(firstNames[i])
    const { result } = renderHook(() => useIconNode('badge'))
    const failed = renderHook(() => useBucketsFailed([i]))
    expect(failed.result.current).toBe(false)
    await waitFor(() => expect(result.current).toBeNull())
    expect(bucketFailed(i)).toBe(true)
    expect(failed.result.current).toBe(true)
    requestBucket(i)
    expect(broken.calls).toEqual([firstNames[i]])
  })
})
