/**
 * Test doubles for the live stream: an EventSource driven by the test and a
 * BroadcastChannel bus shared by the "tabs" of one test. Messages on the bus
 * arrive on a zero timer, like the real channel, so fake timers deliver them.
 */

type Listener = (e: MessageEvent) => void

export class FakeEventSource {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSED = 2
  static instances: FakeEventSource[] = []

  readonly url: string
  readyState = FakeEventSource.CONNECTING
  onopen: ((e: Event) => void) | null = null
  onerror: ((e: Event) => void) | null = null
  private listeners = new Map<string, Listener[]>()

  constructor(url: string) {
    this.url = url
    FakeEventSource.instances.push(this)
  }

  /** Streams that were opened and not closed. */
  static live(): FakeEventSource[] {
    return FakeEventSource.instances.filter((es) => es.readyState !== FakeEventSource.CLOSED)
  }

  static reset() {
    FakeEventSource.instances = []
  }

  addEventListener(type: string, fn: Listener) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), fn])
  }

  removeEventListener(type: string, fn: Listener) {
    this.listeners.set(type, (this.listeners.get(type) ?? []).filter((l) => l !== fn))
  }

  close() {
    this.readyState = FakeEventSource.CLOSED
  }

  /** The server answered 200: the stream is open. */
  open() {
    this.readyState = FakeEventSource.OPEN
    this.onopen?.(new Event('open'))
  }

  /** A frame of the given event type; lastEventId as the browser reports it. */
  emit(type: string, data: unknown, lastEventId = '') {
    const e = new MessageEvent(type, { data: JSON.stringify(data), lastEventId })
    for (const fn of this.listeners.get(type) ?? []) fn(e)
  }

  /** The connection failed; closed is how the browser reports a non-200 answer. */
  fail(closed: boolean) {
    this.readyState = closed ? FakeEventSource.CLOSED : FakeEventSource.CONNECTING
    this.onerror?.(new Event('error'))
  }
}

/**
 * A BroadcastChannel class whose instances share one bus. Setting
 * bus.dropping makes posted messages get lost, as if the tabs could not hear
 * each other.
 */
export function fakeBroadcastBus() {
  const members = new Set<FakeChannel>()
  const bus = { dropping: false }

  class FakeChannel {
    readonly name: string
    onmessage: ((e: MessageEvent) => void) | null = null
    private closed = false

    constructor(name: string) {
      this.name = name
      members.add(this)
    }

    postMessage(data: unknown) {
      if (this.closed) throw new Error('posted on a closed channel')
      if (bus.dropping) return
      const copy = structuredClone(data)
      for (const m of members) {
        if (m === this || m.name !== this.name) continue
        setTimeout(() => {
          if (!m.closed) m.onmessage?.(new MessageEvent('message', { data: copy }))
        }, 0)
      }
    }

    close() {
      this.closed = true
      members.delete(this)
    }
  }

  return Object.assign(bus, { BroadcastChannel: FakeChannel as unknown as typeof BroadcastChannel, members })
}
