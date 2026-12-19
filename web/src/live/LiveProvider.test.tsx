import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { act, render, screen } from '@testing-library/react'
import { useEffect } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { FakeEventSource } from '../test/live'
import { resetChanges, useFlash } from './changes'
import { clientId } from './clientId'
import { useLiveControl, useLiveStatus } from './context'
import { LiveProvider } from './LiveProvider'
import type { LiveEvent } from './types'

beforeEach(() => {
  vi.useFakeTimers()
  FakeEventSource.reset()
  vi.stubGlobal('EventSource', FakeEventSource)
  vi.stubGlobal('BroadcastChannel', undefined)
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('LiveProvider', () => {
  it('applies events, reports status and closes its stream on unmount', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const fetchLabels = vi.fn(() => Promise.resolve(['l1']))
    const seen: LiveEvent[][] = []
    function Probe() {
      useQuery({ queryKey: ['labels'], queryFn: fetchLabels })
      const { connected } = useLiveStatus()
      const { onFlush } = useLiveControl()
      // Runs before the provider's own effect, which starts the stream.
      useEffect(() => onFlush((events) => seen.push(events)), [onFlush])
      return <span>{connected ? 'up' : 'down'}</span>
    }
    const view = render(
      <QueryClientProvider client={qc}>
        <LiveProvider>
          <Probe />
        </LiveProvider>
      </QueryClientProvider>,
    )
    await act(() => vi.advanceTimersByTimeAsync(0))
    expect(fetchLabels).toHaveBeenCalledTimes(1)
    expect(screen.getByText('down')).toBeInTheDocument()

    const es = FakeEventSource.instances[0]
    expect(es.url).toBe('/api/events')
    act(() => es.open())
    expect(screen.getByText('up')).toBeInTheDocument()

    const event = { kind: 'label', action: 'create', id: 'l2', via: 'mcp', at: '2026-12-18T20:00:00.000Z' }
    act(() => es.emit('message', event, 'e:1'))
    await act(() => vi.advanceTimersByTimeAsync(150))
    expect(fetchLabels).toHaveBeenCalledTimes(2)
    expect(seen).toEqual([[event]])

    view.unmount()
    expect(es.readyState).toBe(FakeEventSource.CLOSED)
  })
  it('highlights issues changed elsewhere, not by this tab, once their refetch is done', async () => {
    resetChanges()
    const qc = new QueryClient()
    let answer!: (v: unknown) => void
    let calls = 0
    const fetchIssues = vi.fn(() => (calls++ === 0 ? Promise.resolve([]) : new Promise((res) => (answer = res))))
    function Probe() {
      useQuery({ queryKey: ['issues'], queryFn: fetchIssues })
      return (
        <span>
          {useFlash('i1') ? 'flash-1' : 'calm-1'} {useFlash('i2') ? 'flash-2' : 'calm-2'}
        </span>
      )
    }
    render(
      <QueryClientProvider client={qc}>
        <LiveProvider>
          <Probe />
        </LiveProvider>
      </QueryClientProvider>,
    )
    await act(() => vi.advanceTimersByTimeAsync(0))
    const es = FakeEventSource.instances[0]
    act(() => es.open())
    act(() => es.emit('message', { kind: 'issue', action: 'update', id: 'i1', via: 'mcp', actorName: 'A', at: '2026-12-19T10:00:00.000Z' }, 'e:1'))
    act(() => es.emit('message', { kind: 'issue', action: 'update', id: 'i2', via: 'web', client: clientId, at: '2026-12-19T10:00:00.000Z' }, 'e:2'))
    await act(() => vi.advanceTimersByTimeAsync(150))
    expect(fetchIssues).toHaveBeenCalledTimes(2)
    expect(screen.getByText('calm-1 calm-2')).toBeInTheDocument() // refetch not answered yet
    answer([])
    await act(() => vi.advanceTimersByTimeAsync(0))
    expect(screen.getByText('flash-1 calm-2')).toBeInTheDocument()
    await act(() => vi.advanceTimersByTimeAsync(1500))
    expect(screen.getByText('calm-1 calm-2')).toBeInTheDocument()
    resetChanges()
  })
})
