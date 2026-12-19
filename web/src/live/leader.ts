import { clientId as ownId } from './clientId'
import { openStream, type Stream } from './stream'
import type { LiveMessage } from './types'

/** BroadcastChannel the tabs of one origin share. */
const CHANNEL = 'yalkos-live-1'
/** How often the leader says it is alive. */
const HEARTBEAT_MS = 2_000
/** Silence after which a follower takes the leader for gone. */
const SILENCE_MS = 5_000
/** How long claims are collected before the lowest id wins. */
const CLAIM_MS = 300

/** What tabs say to each other on the channel. */
type Wire =
  | { t: 'hb'; id: string; lastEventId: string; connected: boolean }
  | { t: 'claim'; id: string; lastEventId: string }
  /** A follower's answer to a claim: the last event id it knows. */
  | { t: 'seen'; id: string; lastEventId: string }
  | { t: 'msg'; id: string; lastEventId: string; m: LiveMessage }
  /** The leader is going away: claim now rather than after the silence. */
  | { t: 'bye'; id: string; lastEventId: string }

/**
 * The later of two event ids (<epoch>:<seq>): the higher seq in the same
 * epoch. Across epochs mine is kept unless it is empty; the server answers an
 * id of another epoch with a reset either way.
 */
export function newerId(mine: string, theirs: string): string {
  if (!theirs) return mine
  if (!mine) return theirs
  const [me, ms] = mine.split(':')
  const [te, ts] = theirs.split(':')
  if (me !== te) return mine
  return Number(ts) > Number(ms) ? theirs : mine
}

type Timer = unknown

export type LiveDeps = {
  /** Absent (or undefined): no stream at all. */
  EventSource?: typeof EventSource
  /** Absent (or undefined): the tab runs its own stream. */
  BroadcastChannel?: typeof BroadcastChannel
  now?: () => number
  setTimeout?: (fn: () => void, ms: number) => Timer
  clearTimeout?: (t: Timer) => void
  /** This tab's id; tests give each fake tab its own. */
  clientId?: string
}

function pick<K extends keyof LiveDeps>(deps: LiveDeps, key: K, fallback: LiveDeps[K]): LiveDeps[K] {
  return key in deps ? deps[key] : fallback
}

/**
 * Keeps one live stream per origin and gives its messages to onMessage in
 * every tab. The tabs elect a leader over BroadcastChannel('yalkos-live-1'):
 * the leader holds the EventSource, passes on what it gets and says it is
 * alive every 2 s; a tab that hears nothing for 5 s claims the lead, and of
 * the tabs that claim within 300 ms the lowest id wins. A new leader resumes
 * after the newest event id it or the other tabs saw (they answer a claim
 * with theirs). A leader that stops or whose page is hidden away says bye,
 * and the others claim at once. Without BroadcastChannel the tab is its own
 * leader; without EventSource nothing happens. Returns a function that stops.
 */
export function startLiveStream(onMessage: (m: LiveMessage) => void, deps: LiveDeps = {}): () => void {
  const ES = pick(deps, 'EventSource', globalThis.EventSource)
  if (!ES) return () => {}
  const BC = pick(deps, 'BroadcastChannel', globalThis.BroadcastChannel)
  const now = deps.now ?? (() => Date.now())
  const later = deps.setTimeout ?? ((fn: () => void, ms: number) => setTimeout(fn, ms))
  const cancel = deps.clearTimeout ?? ((t: Timer) => clearTimeout(t as ReturnType<typeof setTimeout>))
  const me = deps.clientId ?? ownId

  // Status goes to onMessage only when it changes.
  let connected = false
  const tell = (m: LiveMessage) => {
    if (m.type === 'status') {
      if (m.connected === connected) return
      connected = m.connected
    }
    onMessage(m)
  }

  if (!BC) {
    const solo = openStream({ EventSource: ES, onMessage: tell, setTimeout: later, clearTimeout: cancel })
    return () => solo.close()
  }

  const ch = new BC(CHANNEL)
  let role: 'claiming' | 'leader' | 'follower' = 'claiming'
  // Last event id known here; while leading, the stream's own is newer.
  let lastEventId = ''
  let lastHeard = now()
  let claimants = new Set<string>()
  let stream: Stream | null = null
  // The one pending timer: heartbeat, silence check or end of the claim.
  let timer: Timer | null = null

  const post = (w: Wire) => ch.postMessage(w)
  const schedule = (fn: () => void, ms: number) => {
    if (timer !== null) cancel(timer)
    timer = later(fn, ms)
  }
  // While leading, the stream's id is the truth (a hello's included, and a
  // new epoch after a server restart).
  const seenId = () => stream?.lastEventId() || lastEventId

  const beat = () => {
    post({ t: 'hb', id: me, lastEventId: seenId(), connected })
    schedule(beat, HEARTBEAT_MS)
  }

  const lead = () => {
    role = 'leader'
    // The stream reports itself once it opens; until then this tab has none.
    tell({ type: 'status', connected: false })
    stream = openStream({
      EventSource: ES,
      after: lastEventId || undefined,
      setTimeout: later,
      clearTimeout: cancel,
      onMessage: (m, last) => {
        lastEventId = last
        tell(m)
        post({ t: 'msg', id: me, lastEventId: last, m })
      },
    })
    beat()
  }

  /** Stops leading: closes the stream, keeping the last id it saw. */
  const dropStream = () => {
    lastEventId = seenId()
    stream?.close()
    stream = null
  }

  const check = () => {
    const quiet = now() - lastHeard
    if (quiet >= SILENCE_MS) claim()
    else schedule(check, SILENCE_MS - quiet)
  }

  const follow = () => {
    role = 'follower'
    claimants = new Set()
    check()
  }

  const claim = () => {
    role = 'claiming'
    claimants = new Set([me])
    post({ t: 'claim', id: me, lastEventId })
    schedule(() => {
      if ([...claimants].sort()[0] === me) return lead()
      // The winner leads now; give it the usual time to be heard.
      lastHeard = now()
      follow()
    }, CLAIM_MS)
  }

  /** The leader says it is going: the others claim at once. */
  const resign = () => {
    if (role !== 'leader') return
    dropStream()
    post({ t: 'bye', id: me, lastEventId })
    lastHeard = now()
    follow()
  }

  ch.onmessage = (e: MessageEvent) => {
    const w = e.data as Wire
    switch (w.t) {
      case 'claim':
        if (role === 'leader') beat() // a leader answers at once: the claimant follows it
        else if (role === 'follower') post({ t: 'seen', id: me, lastEventId })
        else {
          claimants.add(w.id)
          lastEventId = newerId(lastEventId, w.lastEventId)
          // A tab that opened later did not hear this claim: repeat it when
          // it would change who wins there. Only the lower id answers, so it ends.
          if (w.id > me) post({ t: 'claim', id: me, lastEventId })
          // A lower id wins there: tell it what this tab knows.
          else if (lastEventId) post({ t: 'seen', id: me, lastEventId })
        }
        return
      case 'seen':
        // A new tab must not resume from an older id than the others know.
        if (role === 'claiming') lastEventId = newerId(lastEventId, w.lastEventId)
        return
      case 'bye':
        lastEventId = newerId(lastEventId, w.lastEventId)
        if (role === 'follower') claim()
        return
    }
    if (role === 'leader') {
      // Two leaders (tabs that could not hear each other): the lower id keeps it.
      if (w.id > me) return
      dropStream()
    }
    lastHeard = now()
    // The leader's stream is the truth, a new server epoch included.
    if (w.lastEventId) lastEventId = w.lastEventId
    if (role !== 'follower') follow()
    tell(w.t === 'msg' ? w.m : { type: 'status', connected: w.connected })
  }

  // A page that is unloaded (or put in the back-forward cache) hands over.
  const onPageHide = () => resign()
  globalThis.addEventListener?.('pagehide', onPageHide)

  claim()

  return () => {
    globalThis.removeEventListener?.('pagehide', onPageHide)
    resign()
    if (timer !== null) cancel(timer)
    timer = null
    ch.onmessage = null
    ch.close()
  }
}
