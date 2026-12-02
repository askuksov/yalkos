import { act, fireEvent, render, screen } from '@testing-library/react'
import { loadNames } from 'virtual:lucide-icons'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { bucketOf } from '../../ui/lucide'
import { IconSearch } from './IconPicker'

const asked = vi.hoisted(() => new Set<number>())

// Real icons that remember which buckets were asked for.
vi.mock('virtual:lucide-icons', async (orig) => {
  const actual = await orig<typeof import('virtual:lucide-icons')>()
  return {
    ...actual,
    loaders: actual.loaders.map((load, i) => () => {
      asked.add(i)
      return load()
    }),
  }
})

let names: string[]
beforeEach(async () => {
  names = (await loadNames()).default
  vi.useFakeTimers()
})
afterEach(() => {
  vi.useRealTimers()
})

it('loads icons only where scrolling stops', () => {
  render(<IconSearch names={names} value="" onPick={() => {}} />)
  const atStart = new Set(asked)
  expect(atStart).toEqual(new Set(names.slice(0, 80).map(bucketOf)))

  const list = screen.getByRole('listbox', { name: 'Icons' })
  for (let i = 1; i <= 20; i++) {
    fireEvent.scroll(list, { target: { scrollTop: 400 * i } })
    act(() => {
      vi.advanceTimersByTime(10)
    })
  }
  expect(asked).toEqual(atStart)
  act(() => {
    vi.advanceTimersByTime(100)
  })
  expect(asked).toEqual(new Set([...atStart, ...names.slice(1936).map(bucketOf)]))
})
