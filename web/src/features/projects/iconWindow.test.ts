import { describe, expect, it } from 'vitest'

import { iconWindow } from './iconWindow'

describe('iconWindow', () => {
  it.each([
    // 8 rows in view (the last one cut) and 2 spare rows below.
    [0, 2009, { from: 0, to: 80, height: 8064 }],
    // 2 spare rows on both sides of a row in the middle.
    [3200, 2009, { from: 784, to: 880, height: 8064 }],
    [8000, 2009, { from: 1936, to: 2009, height: 8064 }],
    // A scroll position left over from a longer list counts as the end.
    [9999, 2009, { from: 1936, to: 2009, height: 8064 }],
    [8000, 3, { from: 0, to: 3, height: 32 }],
    [0, 3, { from: 0, to: 3, height: 32 }],
    [9999, 0, { from: 0, to: 0, height: 0 }],
  ])('at %i of %i icons', (scrollTop, count, want) => {
    expect(iconWindow(scrollTop, count)).toEqual(want)
  })
})
