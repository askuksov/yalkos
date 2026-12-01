import { Icon } from 'lucide-react'

import { hueOf } from '../../ui/avatarColor'
import { useIconNode } from '../../ui/lucide'
import s from './projects.module.css'

type Props = { project: { id: string; icon: string | null; color: string | null } }

/**
 * The project's icon in its color, next to the project name. A square stands in
 * when there is no icon, the text is not one, or it failed to load; the
 * slot stays empty while the icon loads, so the square does not flash.
 */
export function ProjectIcon({ project }: Props) {
  const node = useIconNode(project.icon)
  const color = project.color ?? `hsl(${hueOf(project.id)} 45% 50%)`
  const shown = node === 'loading' ? 'loading' : node ? 'icon' : 'square'
  return (
    <span className={s.projectIcon} data-icon={shown} aria-hidden>
      {shown === 'square' && <span className={s.square} style={{ background: color }} />}
      {node !== null && node !== 'loading' && <Icon iconNode={node} size={16} color={color} />}
    </span>
  )
}
