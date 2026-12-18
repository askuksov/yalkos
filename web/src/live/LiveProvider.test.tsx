import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { act, render, screen } from '@testing-library/react'
import { useEffect } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { FakeEventSource } from '../test/live'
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
})
