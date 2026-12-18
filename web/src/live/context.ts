import { createContext, useContext } from 'react'

import type { LiveEvent } from './types'

export type LiveStatus = {
  connected: boolean
  /** When connected last changed (ms since epoch). */
  since: number
}

export type LiveControl = {
  /** Holds refetches from live events, e.g. while a card is dragged; pauses nest. */
  pause(): void
  /** Ends one pause; when none is left, what was held is applied at once. */
  resume(): void
  /**
   * Calls listener after each applied batch with its events from elsewhere
   * (not caused by this tab). Returns a function that unsubscribes.
   */
  onFlush(listener: (events: LiveEvent[]) => void): () => void
}

// Outside LiveProvider (tests of single components): connected, no stream.
export const LiveStatusContext = createContext<LiveStatus>({ connected: true, since: 0 })

export const LiveControlContext = createContext<LiveControl>({
  pause: () => {},
  resume: () => {},
  onFlush: () => () => {},
})

/** Whether the live stream is connected, and since when. */
export function useLiveStatus(): LiveStatus {
  return useContext(LiveStatusContext)
}

/** Pause/resume of live refetches and the feed of others' changes. */
export function useLiveControl(): LiveControl {
  return useContext(LiveControlContext)
}
