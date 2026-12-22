import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { clientId } from './clientId'
import { resetChanges, markForeign, useFlash, useLastForeignChange } from './changes'
import type { LiveEvent } from './types'

const event = (over: Partial<LiveEvent> = {}): LiveEvent => ({ kind: 'issue', action: 'update', id: 'i1', via: 'mcp', actorName: 'Oleksandr', at: '2026-12-19T10:00:00.000Z', ...over })

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-19T10:00:00.000Z'))
  resetChanges()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('changes from elsewhere', () => {
  it('ignores a change made by this tab', () => {
    const { result } = renderHook(() => ({ flash: useFlash('i1'), last: useLastForeignChange('i1') }))
    act(() => markForeign(event({ client: clientId })))
    expect(result.current).toEqual({ flash: false, last: undefined })
  })

  it('marks a foreign change and records who, how and when', () => {
    const { result } = renderHook(() => ({ flash: useFlash('i1'), last: useLastForeignChange('i1') }))
    act(() => markForeign(event({ client: 'someone-else' })))
    expect(result.current.flash).toBe(true)
    expect(result.current.last).toEqual({ name: 'Oleksandr', via: 'mcp', at: Date.now() })
  })

  it('does not highlight an inbox event, even with an issue id', () => {
    const { result } = renderHook(() => ({ flash: useFlash('i1'), last: useLastForeignChange('i1') }))
    act(() => markForeign(event({ kind: 'inbox', id: '', issueId: 'i1', client: 'someone-else' })))
    expect(result.current).toEqual({ flash: false, last: undefined })
  })

  it('stops the flash after 1.5 s but keeps the last change', () => {
    const { result } = renderHook(() => ({ flash: useFlash('i1'), last: useLastForeignChange('i1') }))
    act(() => markForeign(event()))
    act(() => vi.advanceTimersByTime(1499))
    expect(result.current.flash).toBe(true)
    act(() => vi.advanceTimersByTime(1))
    expect(result.current.flash).toBe(false)
    expect(result.current.last?.via).toBe('mcp')
  })

  it('restarts the 1.5 s when the issue changes again', () => {
    const { result } = renderHook(() => useFlash('i1'))
    act(() => markForeign(event()))
    act(() => vi.advanceTimersByTime(1000))
    act(() => markForeign(event()))
    act(() => vi.advanceTimersByTime(1000))
    expect(result.current).toBe(true)
    act(() => vi.advanceTimersByTime(500))
    expect(result.current).toBe(false)
  })

  it('finds the issue of comments, attachments and git links, and skips other kinds', () => {
    const { result } = renderHook(() => ({ a: useFlash('i1'), b: useFlash('i2'), c: useFlash('i3'), d: useFlash('l1'), e: useFlash('m1') }))
    act(() => {
      markForeign(event({ kind: 'comment', id: 'c1', issueId: 'i1' }))
      markForeign(event({ kind: 'attachment', id: 'a1', issueId: 'i2' }))
      markForeign(event({ kind: 'gitlink', id: 'g1', issueId: 'i3' }))
      markForeign(event({ kind: 'label', id: 'l1' }))
      markForeign(event({ kind: 'milestone', id: 'm1' }))
      markForeign(event({ kind: 'comment', id: 'c2' })) // removed row: no issue
    })
    expect(result.current).toEqual({ a: true, b: true, c: true, d: false, e: false })
  })

  it('has no actor name for a git hosting change', () => {
    const { result } = renderHook(() => useLastForeignChange('i1'))
    act(() => markForeign(event({ via: 'github', actorName: undefined })))
    expect(result.current).toEqual({ name: undefined, via: 'github', at: Date.now() })
  })

  it('keeps issues apart and stops notifying an unmounted hook', () => {
    const renders = vi.fn()
    const other = renderHook(() => {
      renders()
      return useFlash('i2')
    })
    renders.mockClear()
    act(() => markForeign(event()))
    expect(other.result.current).toBe(false)
    expect(renders).not.toHaveBeenCalled()
    other.unmount()
    act(() => markForeign(event({ id: 'i2' })))
    expect(renders).not.toHaveBeenCalled()
  })
})
