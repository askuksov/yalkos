import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { FakeEventSource, fakeBroadcastBus } from '../test/live'
import { startLiveStream } from './leader'
import type { LiveMessage } from './types'

const ES = FakeEventSource as unknown as typeof EventSource

beforeEach(() => {
  vi.useFakeTimers()
  FakeEventSource.reset()
})

// Tabs a failed test left running would answer the next test's pagehide.
const running: (() => void)[] = []

afterEach(() => {
  running.splice(0).forEach((stop) => stop())
  vi.useRealTimers()
})

/** Starts n tabs on one bus; ids tab-0 … tab-(n-1) (tab-0 is the lowest). */
function tabs(n: number, bus = fakeBroadcastBus()) {
  const got: LiveMessage[][] = []
  const stops: (() => void)[] = []
  const start = (i: number) => {
    got[i] = []
    stops[i] = startLiveStream((m) => got[i].push(m), {
      EventSource: ES,
      BroadcastChannel: bus.BroadcastChannel,
      clientId: `tab-${i}`,
    })
    running.push(stops[i])
  }
  for (let i = 0; i < n; i++) start(i)
  return { got, stops, start, bus }
}

const issueEvent = { kind: 'issue', action: 'update', id: 'i1', via: 'web', at: '2026-12-18T20:00:00.000Z' }

describe('startLiveStream', () => {
  it('talks on the versioned channel yalkos-live-1', () => {
    const { bus } = tabs(1)
    expect([...bus.members].map((m) => (m as unknown as { name: string }).name)).toEqual(['yalkos-live-1'])
  })

  it('one stream across tabs', async () => {
    const { got, stops, start } = tabs(7)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(FakeEventSource.instances).toHaveLength(1)
    expect(FakeEventSource.instances[0].url).toBe('/api/events')

    // A tab opened later joins the leader instead of opening its own.
    start(7)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(FakeEventSource.instances).toHaveLength(1)

    // Every tab gets what the leader's stream receives.
    const es = FakeEventSource.instances[0]
    es.open()
    es.emit('message', issueEvent, 'e:1')
    await vi.advanceTimersByTimeAsync(0)
    for (const g of got) {
      expect(g).toContainEqual({ type: 'event', id: 'e:1', event: issueEvent })
      expect(g).toContainEqual({ type: 'status', connected: true })
    }

    stops.forEach((stop) => stop())
    expect(FakeEventSource.live()).toHaveLength(0)
  })

  it('takeover resumes after leader closes', async () => {
    const { stops } = tabs(3)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(FakeEventSource.instances).toHaveLength(1)
    const first = FakeEventSource.instances[0]
    first.open()
    first.emit('message', issueEvent, 'e:5')
    await vi.advanceTimersByTimeAsync(0)

    stops[0]() // tab-0, the leader, closes
    expect(first.readyState).toBe(FakeEventSource.CLOSED)
    await vi.advanceTimersByTimeAsync(5_300)
    const live = FakeEventSource.live()
    expect(live).toHaveLength(1)
    expect(live[0].url).toBe('/api/events?after=e:5')

    stops.slice(1).forEach((stop) => stop())
    expect(FakeEventSource.live()).toHaveLength(0)
  })

  it('takeover resumes after an id seen only in hello', async () => {
    const { stops, bus } = tabs(3)
    await vi.advanceTimersByTimeAsync(1_000)
    const first = FakeEventSource.instances[0]
    first.open()
    first.emit('hello', { epoch: 'e', seq: 5 }, 'e:5')
    await vi.advanceTimersByTimeAsync(1_500) // a heartbeat carries it
    bus.dropping = true // the leader goes without a word (crash)
    stops[0]()
    bus.dropping = false
    await vi.advanceTimersByTimeAsync(5_300)
    expect(FakeEventSource.live().map((es) => es.url)).toEqual(['/api/events?after=e:5'])
    stops.slice(1).forEach((stop) => stop())
  })

  it('a new tab that wins resumes from the id the others know', async () => {
    const bus = fakeBroadcastBus()
    const { start, stops } = tabs(1, bus) // tab-0 leads
    start(5) // tab-5 follows
    await vi.advanceTimersByTimeAsync(1_000)
    const first = FakeEventSource.instances[0]
    first.open()
    first.emit('message', issueEvent, 'e:5')
    await vi.advanceTimersByTimeAsync(0)
    bus.dropping = true
    stops[0]() // gone without a word: tab-5 still waits for the silence
    bus.dropping = false
    await vi.advanceTimersByTimeAsync(500)
    start(1) // a reloaded tab, knowing nothing, claims and wins over tab-5
    await vi.advanceTimersByTimeAsync(300)
    expect(FakeEventSource.live().map((es) => es.url)).toEqual(['/api/events?after=e:5'])
    expect(FakeEventSource.instances).toHaveLength(2)
    stops[1]()
    stops[5]()
  })

  it('a claiming tab tells a newcomer with a lower id what it knows', async () => {
    const bus = fakeBroadcastBus()
    const { start, stops } = tabs(1, bus) // tab-0 leads
    start(5) // tab-5 follows
    await vi.advanceTimersByTimeAsync(1_000)
    const first = FakeEventSource.instances[0]
    first.open()
    first.emit('message', issueEvent, 'e:5')
    await vi.advanceTimersByTimeAsync(0)
    bus.dropping = true
    stops[0]() // gone without a word
    bus.dropping = false
    await vi.advanceTimersByTimeAsync(5_000) // tab-5 claims after the silence
    await vi.advanceTimersByTimeAsync(100)
    start(1) // a fresh tab claims while tab-5 is claiming, and wins
    await vi.advanceTimersByTimeAsync(400)
    expect(FakeEventSource.live().map((es) => es.url)).toEqual(['/api/events?after=e:5'])
    stops[1]()
    stops[5]()
  })

  it('ids of a restarted server replace those of the old one', async () => {
    const { stops } = tabs(2)
    await vi.advanceTimersByTimeAsync(1_000)
    const first = FakeEventSource.instances[0]
    first.open()
    first.emit('message', issueEvent, 'a:5')
    first.emit('reset', {}, 'b:2') // the server restarted: new epoch
    await vi.advanceTimersByTimeAsync(0)
    stops[0]()
    await vi.advanceTimersByTimeAsync(300)
    expect(FakeEventSource.live().map((es) => es.url)).toEqual(['/api/events?after=b:2'])
    stops[1]()
  })

  it('a leader that stops says bye and the others take over at once', async () => {
    const { stops } = tabs(3)
    await vi.advanceTimersByTimeAsync(1_000)
    const first = FakeEventSource.instances[0]
    first.open()
    first.emit('message', issueEvent, 'e:7')
    await vi.advanceTimersByTimeAsync(0)
    stops[0]()
    await vi.advanceTimersByTimeAsync(300)
    expect(FakeEventSource.live().map((es) => es.url)).toEqual(['/api/events?after=e:7'])
    stops.slice(1).forEach((stop) => stop())
  })

  it('a leader whose page is hidden away hands over', async () => {
    const { stops } = tabs(2)
    await vi.advanceTimersByTimeAsync(1_000)
    const first = FakeEventSource.instances[0]
    first.open()
    first.emit('message', issueEvent, 'e:8')
    await vi.advanceTimersByTimeAsync(0)
    window.dispatchEvent(new Event('pagehide'))
    expect(first.readyState).toBe(FakeEventSource.CLOSED)
    await vi.advanceTimersByTimeAsync(10_000)
    // tab-1 leads now; tab-0 (back from the cache) follows it.
    expect(FakeEventSource.live().map((es) => es.url)).toEqual(['/api/events?after=e:8'])
    expect(FakeEventSource.instances).toHaveLength(2)
    stops.forEach((stop) => stop())
    expect(FakeEventSource.live()).toHaveLength(0)
  })

  it('no BroadcastChannel → own stream', () => {
    const got: LiveMessage[] = []
    const stop = startLiveStream((m) => got.push(m), { EventSource: ES, BroadcastChannel: undefined })
    expect(FakeEventSource.instances).toHaveLength(1)
    expect(FakeEventSource.instances[0].url).toBe('/api/events')
    FakeEventSource.instances[0].emit('reset', {}, 'e:9')
    expect(got).toEqual([{ type: 'reset' }])
    stop()
    expect(FakeEventSource.live()).toHaveLength(0)
  })

  it('two leaders settle on the lowest id', async () => {
    const bus = fakeBroadcastBus()
    bus.dropping = true // the tabs cannot hear each other while claiming
    const { stops } = tabs(2, bus)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(FakeEventSource.live()).toHaveLength(2)
    bus.dropping = false
    await vi.advanceTimersByTimeAsync(5_000)
    expect(FakeEventSource.live()).toEqual([FakeEventSource.instances[0]])
    stops.forEach((stop) => stop())
  })

  it('without EventSource does nothing', () => {
    const got: LiveMessage[] = []
    const stop = startLiveStream((m) => got.push(m), { EventSource: undefined, BroadcastChannel: undefined })
    stop()
    expect(got).toEqual([])
  })
})
