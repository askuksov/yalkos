import { render } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { PageHeader } from './PageHeader'

describe('PageHeader', () => {
  let callback: ResizeObserverCallback | undefined
  const disconnect = vi.fn()

  beforeEach(() => {
    callback = undefined
    disconnect.mockClear()
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(cb: ResizeObserverCallback) {
          callback = cb
        }
        observe() {}
        unobserve() {}
        disconnect = disconnect
      },
    )
  })
  afterEach(() => vi.unstubAllGlobals())

  it('publishes its height to the scroll container', () => {
    const { container, unmount } = render(
      <main>
        <PageHeader title="X" />
      </main>,
    )
    const main = container.querySelector('main') as HTMLElement
    callback?.([{ borderBoxSize: [{ blockSize: 57, inlineSize: 0 }] } as unknown as ResizeObserverEntry], {} as ResizeObserver)
    expect(main.style.getPropertyValue('--page-header-h')).toBe('57px')
    unmount()
    expect(main.style.getPropertyValue('--page-header-h')).toBe('')
    expect(disconnect).toHaveBeenCalled()
  })
})
