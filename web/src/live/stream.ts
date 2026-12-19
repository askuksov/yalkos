import type { LiveEvent, LiveMessage } from './types'

/** First wait before reopening a stream the server refused. */
const RETRY_MIN_MS = 1_000
/** Longest wait between attempts to reopen a refused stream. */
const RETRY_MAX_MS = 15_000

/** The event in a frame's data, or null when it does not hold one. */
function parse(data: unknown): LiveEvent | null {
  try {
    const v: unknown = JSON.parse(data as string)
    if (v && typeof v === 'object' && typeof (v as LiveEvent).kind === 'string') return v as LiveEvent
  } catch {
    // Not JSON.
  }
  return null
}

export type StreamOptions = {
  EventSource: typeof EventSource
  /** Id of the last event already seen: the stream resumes after it. */
  after?: string
  /** Called with each message and the id of the last event seen so far. */
  onMessage: (m: LiveMessage, lastEventId: string) => void
  setTimeout?: (fn: () => void, ms: number) => unknown
  clearTimeout?: (t: unknown) => void
}

export type Stream = {
  /** Id of the last event seen, '' before any. */
  lastEventId(): string
  close(): void
}

/**
 * Opens GET /api/events and turns its frames into messages. A dropped
 * connection is retried by the browser itself, with Last-Event-ID; a refused
 * one (401, 429, 503: the browser gives up on any non-200 answer) is reopened
 * here after a wait that doubles from 1 s up to 15 s, resuming with ?after=;
 * the wait is cut short when the browser reports it is online again.
 * Status messages are sent only when connected changes.
 */
export function openStream(opts: StreamOptions): Stream {
  const ES = opts.EventSource
  const later = opts.setTimeout ?? ((fn: () => void, ms: number) => setTimeout(fn, ms))
  const cancel = opts.clearTimeout ?? ((t: unknown) => clearTimeout(t as ReturnType<typeof setTimeout>))
  let last = opts.after ?? ''
  let connected = false
  let closed = false
  let wait = RETRY_MIN_MS
  let es: EventSource | null = null
  let retry: unknown = null

  const status = (next: boolean) => {
    if (next === connected) return
    connected = next
    opts.onMessage({ type: 'status', connected }, last)
  }

  // A frame's id is the browser's last-event-id buffer: it stays as it was
  // when a frame carries none, so only a non-empty one is taken.
  const seen = (e: MessageEvent) => {
    if (e.lastEventId) last = e.lastEventId
  }

  const onEvent = (e: MessageEvent) => {
    seen(e)
    const event = parse(e.data)
    // Unreadable: no way to tell what changed, so reload what is shown.
    opts.onMessage(event ? { type: 'event', id: e.lastEventId, event } : { type: 'reset' }, last)
  }

  const onReset = (e: MessageEvent) => {
    seen(e)
    opts.onMessage({ type: 'reset' }, last)
  }

  const connect = () => {
    retry = null
    // Ids are <hex epoch>:<number>, safe in a query string as they are.
    const s = new ES('/api/events' + (last ? '?after=' + last : ''))
    es = s
    s.onopen = () => {
      wait = RETRY_MIN_MS
      status(true)
    }
    s.onerror = () => {
      status(false)
      if (s.readyState !== ES.CLOSED || closed) return
      s.close()
      retry = later(connect, wait)
      wait = Math.min(wait * 2, RETRY_MAX_MS)
    }
    s.addEventListener('hello', seen)
    s.addEventListener('message', onEvent)
    s.addEventListener('reset', onReset)
  }

  // Back online: try again at once, from the first wait.
  const onOnline = () => {
    if (closed || retry === null) return
    cancel(retry)
    wait = RETRY_MIN_MS
    connect()
  }
  window.addEventListener('online', onOnline)

  connect()

  return {
    lastEventId: () => last,
    close: () => {
      closed = true
      window.removeEventListener('online', onOnline)
      if (retry !== null) cancel(retry)
      retry = null
      es?.close()
      es = null
    },
  }
}
