import { describe, expect, it } from 'vitest'

import { ageOf, formatDateTime } from './date'

it('formats as YYYY-MM-DD HH:mm in local time', () => {
  const d = new Date(2026, 9, 30, 9, 5) // local 2026-10-30 09:05
  expect(formatDateTime(d.toISOString())).toBe('2026-10-30 09:05')
})

describe('ageOf', () => {
  const now = Date.UTC(2026, 11, 19, 10, 0, 0)
  const min = 60_000
  it('says now under a minute, then minutes, hours and days', () => {
    expect(ageOf(now - 59_000, now)).toEqual({ unit: 'now', n: 0 })
    expect(ageOf(now - min, now)).toEqual({ unit: 'minute', n: 1 })
    expect(ageOf(now - 59 * min, now)).toEqual({ unit: 'minute', n: 59 })
    expect(ageOf(now - 60 * min, now)).toEqual({ unit: 'hour', n: 1 })
    expect(ageOf(now - 23 * 60 * min, now)).toEqual({ unit: 'hour', n: 23 })
    expect(ageOf(now - 24 * 60 * min, now)).toEqual({ unit: 'day', n: 1 })
  })
  it('treats a time ahead of now as now', () => {
    expect(ageOf(now + 5_000, now)).toEqual({ unit: 'now', n: 0 })
  })
})
