import { act, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ConnectionNote } from './ConnectionNote'
import { type LiveStatus, LiveStatusContext } from './context'

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

function view(status: LiveStatus) {
  const ui = (st: LiveStatus) => (
    <LiveStatusContext.Provider value={st}>
      <ConnectionNote />
    </LiveStatusContext.Provider>
  )
  const r = render(ui(status))
  return (next: LiveStatus) => r.rerender(ui(next))
}

describe('ConnectionNote', () => {
  it('says Reconnecting… only after 10 s without a stream', () => {
    const update = view({ connected: false, since: Date.now() })
    act(() => vi.advanceTimersByTime(9_999))
    expect(screen.queryByRole('status')).toBeNull()
    act(() => vi.advanceTimersByTime(1))
    expect(screen.getByRole('status')).toHaveTextContent('Reconnecting…')

    update({ connected: true, since: Date.now() })
    expect(screen.queryByRole('status')).toBeNull()

    // A new outage waits its own 10 s.
    update({ connected: false, since: Date.now() })
    expect(screen.queryByRole('status')).toBeNull()
    act(() => vi.advanceTimersByTime(10_000))
    expect(screen.getByRole('status')).toBeInTheDocument()
  })
})
