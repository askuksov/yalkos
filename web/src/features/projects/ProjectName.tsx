import { Lock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { ProjectVisibility } from '../../gql/graphql'
import s from './projects.module.css'

type Props = { project: { name: string; visibility: ProjectVisibility } }

/** A project's name, with a lock before it when the project is private. */
export function ProjectName({ project }: Props) {
  const { t } = useTranslation('projects')
  return (
    <span className={s.projectName}>
      {project.visibility === 'PRIVATE' && (
        <span role="img" className={s.privateMark} aria-label={t('visibility.privateMark')}>
          <Lock size={12} aria-hidden />
        </span>
      )}
      {/* Keeps the mark and the name apart in the accessible name; the flex layout drops it. */}
      {project.visibility === 'PRIVATE' && ' '}
      <span className={s.projectNameText}>{project.name}</span>
    </span>
  )
}
