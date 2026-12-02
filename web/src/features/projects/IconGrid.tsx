import { Icon } from 'lucide-react'
import { type Ref, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { bucketOf, requestBucket, useBucketsFailed, useIconNode } from '../../ui/lucide'
import s from './icons.module.css'
import { CELL, COLUMNS, iconWindow, optionId, VIEW } from './iconWindow'

// Scrolling past icons does not load them; stopping does.
const settleMs = 100

type Props = {
  ref: Ref<HTMLDivElement>
  id: string
  names: string[]
  value: string
  /** Index of the active icon. */
  active: number
  scrollTop: number
  onScroll: (scrollTop: number) => void
  onActive: (index: number) => void
  onPick: (name: string) => void
}

/** The icons in view (and a few rows around them) out of a long list. */
export function IconGrid({ ref, id, names, value, active, scrollTop, onScroll, onActive, onPick }: Props) {
  const { t } = useTranslation('projects')
  const { from, to, height } = iconWindow(scrollTop, names.length)
  const shown = names.slice(from, to)
  const buckets = [...new Set(shown.map(bucketOf))]
  const key = buckets.join()
  const failed = useBucketsFailed(buckets)

  const started = useRef(false)
  useEffect(() => {
    const load = () => key.split(',').forEach((i) => i && requestBucket(Number(i)))
    if (!started.current) {
      started.current = true
      load()
      return
    }
    const timer = setTimeout(load, settleMs)
    return () => clearTimeout(timer)
  }, [key, scrollTop])

  return (
    <>
      <div ref={ref} id={id} role="listbox" aria-label={t('icons.list')} tabIndex={-1} className={s.list} style={{ blockSize: VIEW }} onScroll={(e) => onScroll(e.currentTarget.scrollTop)}>
        <div role="none" className={s.canvas} style={{ blockSize: height }}>
          <div role="none" className={s.grid} style={{ gridTemplateColumns: `repeat(${COLUMNS}, ${CELL}px)`, gridAutoRows: CELL, insetBlockStart: (from / COLUMNS) * CELL }}>
            {shown.map((name, i) => (
              <div
                key={name}
                id={optionId(id, from + i)}
                role="option"
                aria-label={name}
                title={name}
                aria-setsize={names.length}
                aria-posinset={from + i + 1}
                aria-selected={name === value}
                className={[s.cell, from + i === active ? s.active : ''].join(' ')}
                onMouseMove={(e) => {
                  // Scrolling with the arrows moves cells under a resting mouse.
                  if (e.movementX || e.movementY) onActive(from + i)
                }}
                onClick={() => onPick(name)}
              >
                <Glyph name={name} />
              </div>
            ))}
          </div>
        </div>
      </div>
      {failed && (
        <p role="alert" className={s.message}>
          {t('icons.failed')}
        </p>
      )}
    </>
  )
}

function Glyph({ name }: { name: string }) {
  const node = useIconNode(name, { request: false })
  if (node === null || node === 'loading') return <span className={s.blank} />
  return <Icon iconNode={node} size={18} aria-hidden />
}
