import { Ban, Plus, Target } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Picker } from '../../ui/Picker'

type Item = { key: string; label: string; id: string | null; create?: string }

type Props = {
  milestones: { id: string; name: string }[]
  value: string | null
  onSelect: (milestoneId: string | null) => void
  /** Creates a milestone named so; without it the picker offers no "Create milestone". */
  onCreate?: (name: string) => void
  /** Every milestone name of the project, finished ones too: names are unique, so none of them is offered for creation. */
  takenNames?: string[]
  onClose: () => void
}

/**
 * The project's milestones in manual order, then "No milestone". With onCreate
 * and text that names no milestone, offers "Create milestone".
 */
export function MilestonePicker({ milestones, value, onSelect, onCreate, takenNames, onClose }: Props) {
  const { t } = useTranslation('issues')
  const [q, setQ] = useState('')
  const name = q.trim()
  const needle = name.toLowerCase()
  const all: Item[] = [...milestones.map((m) => ({ key: m.id, label: m.name, id: m.id })), { key: 'none', label: t('milestones.none'), id: null }]
  const shown = needle ? all.filter((i) => i.label.toLowerCase().includes(needle)) : all
  const exact = [...milestones.map((m) => m.name), ...(takenNames ?? [])].some((n) => n.toLowerCase() === needle)
  const items: Item[] =
    onCreate && needle && !exact ? [...shown, { key: `create:${name}`, label: t('milestones.createNamed', { name }), id: null, create: name }] : shown
  return (
    <Picker
      items={items}
      value={items.find((i) => i.create === undefined && i.id === value) ?? null}
      getKey={(i) => i.key}
      getLabel={(i) => i.label}
      onQuery={setQ}
      renderItem={(i) => (
        <>
          {i.create !== undefined ? <Plus size={14} aria-hidden /> : i.id ? <Target size={14} aria-hidden /> : <Ban size={14} aria-hidden />}
          <span>{i.label}</span>
        </>
      )}
      onSelect={(i) => {
        if (i.create !== undefined) onCreate?.(i.create)
        else onSelect(i.id)
      }}
      onClose={onClose}
      placeholder={t('milestones.milestone')}
    />
  )
}
