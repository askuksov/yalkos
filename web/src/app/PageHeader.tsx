import { type ReactNode, useLayoutEffect, useRef } from 'react'

import s from './app.module.css'
import { useTitle } from './useTitle'

const HEIGHT_VAR = '--page-header-h'

/** Main-area header: scope title on the left, actions on the right. */
export function PageHeader({ title, prefix, children }: { title: string; prefix?: ReactNode; children?: ReactNode }) {
  useTitle(title)
  const ref = useRef<HTMLElement>(null)

  // Publish the header height on the scroll container, so sticky group headers
  // and scroll padding can sit right below the (possibly wrapped) header.
  useLayoutEffect(() => {
    const el = ref.current
    const main = el?.closest('main')
    if (!el || !main) return
    const set = (px: number) => main.style.setProperty(HEIGHT_VAR, `${px}px`)
    set(el.getBoundingClientRect().height)
    let observer: ResizeObserver | undefined
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver((entries) => {
        const size = entries[entries.length - 1]?.borderBoxSize?.[0]?.blockSize
        if (size !== undefined) set(size)
      })
      observer.observe(el)
    }
    return () => {
      observer?.disconnect()
      main.style.removeProperty(HEIGHT_VAR)
    }
  }, [])

  return (
    <header ref={ref} className={s.header}>
      {prefix}
      <h1>{title}</h1>
      <div className={s.headerActions}>{children}</div>
    </header>
  )
}
