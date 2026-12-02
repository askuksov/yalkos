import { useId, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { loadNames } from 'virtual:lucide-icons'

import { Button } from '../../ui/Button'
import { bucketFailed, bucketOf, useIconNode } from '../../ui/lucide'
import { Popover } from '../../ui/Popover'
import { IconGrid } from './IconGrid'
import s from './icons.module.css'
import { CELL, COLUMNS, iconWindow, optionId, VIEW } from './iconWindow'
import { ProjectIcon } from './ProjectIcon'
import ps from './projects.module.css'

type Props = {
  /** Icon name, '' for none; other text was typed before there was a library. */
  value: string
  onChange: (icon: string) => void
  project: { id: string; color: string | null }
  disabled?: boolean
}

/** A button with the project icon that opens the icon library. */
export function IconPicker({ value, onChange, project, disabled }: Props) {
  const { t } = useTranslation('projects')
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const [open, setOpen] = useState(false)
  const [names, setNames] = useState<string[] | 'failed' | null>(null)
  const unknown = useIconNode(value || null) === null && value !== '' && !bucketFailed(bucketOf(value))
  const toggle = () => {
    setOpen(!open)
    if (open || Array.isArray(names)) return
    setNames(null)
    loadNames().then(
      (m) => setNames(m.default),
      () => setNames('failed'),
    )
  }
  const pick = (icon: string) => {
    onChange(icon)
    setOpen(false)
  }
  return (
    <>
      <Button
        ref={setAnchor}
        className={s.button}
        icon={<ProjectIcon project={{ ...project, icon: value || null }} />}
        aria-label={t('icons.button', { name: value || t('icons.none') })}
        aria-expanded={open}
        disabled={disabled}
        onClick={toggle}
      >
        <span className={s.buttonText}>{value || t('icons.none')}</span>
      </Button>
      {unknown && <p className={ps.hint}>{t('icons.unknown', { value })}</p>}
      <Popover anchor={anchor} open={open} onClose={() => setOpen(false)}>
        <IconSearch names={names} value={value} onPick={pick} />
      </Popover>
    </>
  )
}

type SearchProps = { names: string[] | 'failed' | null; value: string; onPick: (icon: string) => void }

/**
 * Search field, icon grid and "No icon". Focus stays in the field from the start, also
 * while the names load (null); arrows move in the grid.
 */
export function IconSearch({ names, value, onPick }: SearchProps) {
  const { t } = useTranslation(['projects', 'common'])
  const listId = useId()
  const list = useRef<HTMLDivElement>(null)
  const [q, setQ] = useState('')
  const loaded = Array.isArray(names)
  const all = loaded ? names : []
  // Until the user moves or types, the grid stands on the saved icon.
  const saved = Math.max(0, all.indexOf(value))
  const [moved, setActive] = useState<number | null>(null)
  const [scrolled, setScrollTop] = useState<number | null>(null)
  const active = moved ?? saved
  const scrollTop = scrolled ?? Math.max(0, Math.floor(saved / COLUMNS) * CELL - (VIEW - CELL) / 2)
  const needle = q.trim().toLowerCase().replace(/\s+/g, '-')
  const shown = needle ? all.filter((n) => n.includes(needle)) : all
  const { from, to } = iconWindow(scrollTop, shown.length)

  // A new grid element starts at the top; scrollTop knows where the saved icon is.
  const startTop = useRef(scrollTop)
  useLayoutEffect(() => {
    startTop.current = scrollTop
  })
  useLayoutEffect(() => {
    if (list.current) list.current.scrollTop = startTop.current
  }, [loaded])

  const scrollTo = (top: number) => {
    if (list.current) list.current.scrollTop = top
    setScrollTop(top)
  }
  const move = (by: number) => {
    if (!shown.length) return
    const next = Math.max(0, Math.min(active + by, shown.length - 1))
    setActive(next)
    const rowTop = Math.floor(next / COLUMNS) * CELL
    if (rowTop < scrollTop) scrollTo(rowTop)
    else if (rowTop + CELL > scrollTop + VIEW) scrollTo(rowTop + CELL - VIEW)
  }
  const moves: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -COLUMNS, ArrowDown: COLUMNS }

  return (
    <div
      className={s.panel}
      // Pressing the scrollbar or a text must not take the focus from the field.
      onMouseDown={(e) => {
        if (!(e.target instanceof HTMLInputElement)) e.preventDefault()
      }}
    >
      <input
        autoFocus
        className={s.search}
        role="combobox"
        aria-label={t('icons.search')}
        placeholder={t('icons.search')}
        aria-expanded
        aria-controls={listId}
        aria-activedescendant={active >= from && active < to ? optionId(listId, active) : undefined}
        value={q}
        onChange={(e) => {
          setQ(e.target.value)
          setActive(0)
          scrollTo(0)
        }}
        onKeyDown={(e) => {
          if (e.key in moves) {
            e.preventDefault()
            move(moves[e.key])
          } else if (e.key === 'Enter') {
            e.preventDefault()
            if (shown[active]) onPick(shown[active])
          }
        }}
      />
      {loaded && shown.length === 0 && <p className={s.message}>{t('common:pickers.noResults')}</p>}
      {!loaded && (
        <div className={s.waiting} style={{ blockSize: VIEW }}>
          <p role={names ? 'alert' : undefined} className={s.message}>
            {names ? t('icons.failed') : t('common:status.loading')}
          </p>
        </div>
      )}
      {loaded && <IconGrid ref={list} id={listId} names={shown} value={value} active={active} scrollTop={scrollTop} onScroll={setScrollTop} onActive={setActive} onPick={onPick} />}
      <div className={s.footer}>
        <span className={s.name}>{shown[active]}</span>
        <Button size="sm" onClick={() => onPick('')}>
          {t('icons.none')}
        </Button>
      </div>
    </div>
  )
}
