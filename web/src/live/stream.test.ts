import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { request } from '../api/client'
import { DeleteIssueMutation } from '../features/issues/fragments'
import { uploadFile } from '../features/markdown/upload'
import { FakeEventSource } from '../test/live'
import { clientId } from './clientId'
import { openStream } from './stream'
import type { LiveMessage } from './types'

const ES = FakeEventSource as unknown as typeof EventSource

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function json(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }))
}

describe('client id', () => {
  it('is 32 lowercase hex chars', () => {
    expect(clientId).toMatch(/^[0-9a-f]{32}$/)
  })

  it('request sends X-Yalkos-Client', async () => {
    const fetchMock = vi.fn((_url: string, _init?: RequestInit) => json({ data: { deleteIssue: true } }))
    vi.stubGlobal('fetch', fetchMock)
    await request(DeleteIssueMutation, { id: 'i1' })
    const headers = new Headers(fetchMock.mock.calls[0][1]?.headers)
    expect(headers.get('X-Yalkos-Client')).toBe(clientId)
    expect(headers.get('Content-Type')).toBe('application/json')
  })

  it('upload sends X-Yalkos-Client', async () => {
    const fetchMock = vi.fn((_url: string, _init?: RequestInit) =>
      json({ id: 'a1', url: '/u', name: 'x', size: 1, contentType: 'text/plain', inline: false }, 201),
    )
    vi.stubGlobal('fetch', fetchMock)
    await uploadFile(new File(['x'], 'x'))
    expect(new Headers(fetchMock.mock.calls[0][1]?.headers).get('X-Yalkos-Client')).toBe(clientId)
  })
})

describe('openStream', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    FakeEventSource.reset()
  })

  function open(after?: string) {
    const got: { m: LiveMessage; lastEventId: string }[] = []
    const stream = openStream({ EventSource: ES, after, onMessage: (m, lastEventId) => got.push({ m, lastEventId }) })
    return { got, stream, es: () => FakeEventSource.instances.at(-1)! }
  }

  it('turns frames into messages and keeps the last id', () => {
    const { got, stream, es } = open('e:3')
    expect(es().url).toBe('/api/events?after=e:3')
    es().open()
    es().emit('hello', { epoch: 'e', seq: 3 }, '')
    es().emit('message', { kind: 'comment', action: 'create', id: 'c1', issueId: 'i1', via: 'mcp', at: 'now' }, 'e:4')
    es().emit('reset', {}, 'e:5')
    es().emit('message', 'not json{', 'e:6')
    expect(got).toEqual([
      { m: { type: 'status', connected: true }, lastEventId: 'e:3' },
      { m: { type: 'event', id: 'e:4', event: { kind: 'comment', action: 'create', id: 'c1', issueId: 'i1', via: 'mcp', at: 'now' } }, lastEventId: 'e:4' },
      { m: { type: 'reset' }, lastEventId: 'e:5' },
      // A frame that cannot be read leaves no way to tell what changed.
      { m: { type: 'reset' }, lastEventId: 'e:6' },
    ])
    expect(stream.lastEventId()).toBe('e:6')
    stream.close()
    expect(es().readyState).toBe(FakeEventSource.CLOSED)
  })

  it('leaves a dropped connection to the browser to retry', async () => {
    const { got, es } = open()
    es().open()
    es().fail(false)
    await vi.advanceTimersByTimeAsync(120_000)
    expect(FakeEventSource.instances).toHaveLength(1)
    expect(got.map((g) => g.m)).toEqual([
      { type: 'status', connected: true },
      { type: 'status', connected: false },
    ])
  })

  it('a refused stream (401, 429) is retried with backoff up to 15 s', async () => {
    const { got, stream, es } = open()
    es().open()
    es().emit('message', { kind: 'label', id: 'l1', via: 'web', at: 'now' }, 'e:7')
    const delays: number[] = []
    for (let i = 0; i < 9; i++) {
      const before = FakeEventSource.instances.length
      es().fail(true)
      let waited = 0
      while (FakeEventSource.instances.length === before) {
        await vi.advanceTimersByTimeAsync(500)
        waited += 500
      }
      delays.push(waited)
    }
    expect(delays).toEqual([1_000, 2_000, 4_000, 8_000, 15_000, 15_000, 15_000, 15_000, 15_000])
    expect(es().url).toBe('/api/events?after=e:7')
    expect(got.filter((g) => g.m.type === 'status').map((g) => g.m)).toEqual([
      { type: 'status', connected: true },
      { type: 'status', connected: false },
    ])

    // A stream that opens again starts the backoff over.
    es().open()
    es().fail(true)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(es().readyState).toBe(FakeEventSource.CONNECTING)
    stream.close()
    await vi.advanceTimersByTimeAsync(120_000)
    expect(FakeEventSource.live()).toHaveLength(0)
  })

  it('retries a refused stream at once when the browser comes back online', async () => {
    const { stream, es } = open()
    es().open()
    es().fail(true)
    const before = FakeEventSource.instances.length
    window.dispatchEvent(new Event('online'))
    expect(FakeEventSource.instances).toHaveLength(before + 1)
    expect(es().readyState).toBe(FakeEventSource.CONNECTING)
    // The wait that was pending is gone: no second stream appears later.
    await vi.advanceTimersByTimeAsync(60_000)
    expect(FakeEventSource.instances).toHaveLength(before + 1)
    // The backoff starts over from its first step.
    es().fail(true)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(FakeEventSource.instances).toHaveLength(before + 2)
    stream.close()
  })

  it('ignores online while connected or after close', async () => {
    const { stream, es } = open()
    es().open()
    window.dispatchEvent(new Event('online'))
    expect(FakeEventSource.instances).toHaveLength(1)
    es().fail(true)
    stream.close()
    window.dispatchEvent(new Event('online'))
    await vi.advanceTimersByTimeAsync(60_000)
    expect(FakeEventSource.instances).toHaveLength(1)
  })
})
