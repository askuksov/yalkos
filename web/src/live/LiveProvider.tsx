import { useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'

import { type Applier, createApplier } from './apply'
import { markForeign } from './changes'
import { type LiveControl, LiveControlContext, type LiveStatus, LiveStatusContext } from './context'
import { startLiveStream } from './leader'
import type { LiveEvent } from './types'

/**
 * Keeps the query cache in step with live events while the app is shown:
 * one stream per origin (shared by the tabs), events turned into refetches.
 * Gives useLiveStatus and useLiveControl to what it wraps.
 */
export function LiveProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient()
  const [status, setStatus] = useState<LiveStatus>(() => ({ connected: false, since: Date.now() }))
  const applier = useRef<Applier | null>(null)
  // Kept here, not in the applier, so that listeners added by children
  // (whose effects run first) outlive a new applier.
  const [listeners] = useState(() => new Set<(events: LiveEvent[]) => void>())

  const control = useMemo<LiveControl>(
    () => ({
      pause: () => applier.current?.pause(),
      resume: () => applier.current?.resume(),
      onFlush: (listener) => {
        listeners.add(listener)
        return () => {
          listeners.delete(listener)
        }
      },
    }),
    [listeners],
  )

  useEffect(() => {
    const a = createApplier(qc)
    applier.current = a
    const off = a.onFlush((events) => {
      // The highlight store first: listeners may render what it holds.
      events.forEach(markForeign)
      listeners.forEach((l) => l(events))
    })
    const stop = startLiveStream((m) => {
      if (m.type === 'status') setStatus({ connected: m.connected, since: Date.now() })
      else a.push(m)
    })
    return () => {
      stop()
      off()
      a.dispose()
      applier.current = null
    }
  }, [qc, listeners])

  return (
    <LiveControlContext.Provider value={control}>
      <LiveStatusContext.Provider value={status}>{children}</LiveStatusContext.Provider>
    </LiveControlContext.Provider>
  )
}
