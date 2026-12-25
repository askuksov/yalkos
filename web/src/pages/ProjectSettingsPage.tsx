import { Trans, useTranslation } from 'react-i18next'

import { PageHeader } from '../app/PageHeader'
import { useCurrentProject } from '../app/projectContext'
import { useIsAdmin } from '../api/hooks'
import { DangerZone } from '../features/projects/DangerZone'
import { GeneralSettings } from '../features/projects/GeneralSettings'
import { ProjectMembers } from '../features/projects/ProjectMembers'
import { ProjectName } from '../features/projects/ProjectName'
import s from '../features/projects/projects.module.css'
import { StatesEditor } from '../features/projects/StatesEditor'

/**
 * General, states, members, danger zone. Members see the settings read-only;
 * they still leave, and add others to a private project (see ProjectMembers).
 */
export function ProjectSettingsPage() {
  const { t } = useTranslation('projects')
  const project = useCurrentProject()
  const isAdmin = useIsAdmin()
  const readOnly = !isAdmin
  return (
    <>
      <PageHeader
        title={t('settings.title', { name: project.name })}
        heading={<Trans t={t} i18nKey="settings.heading" values={{ name: project.name }} components={{ name: <ProjectName project={project} /> }} />}
      />
      <div className={s.content}>
        {readOnly && <p className={s.muted}>{t(project.visibility === 'PRIVATE' ? 'settings.readOnlyPrivate' : 'settings.readOnly')}</p>}
        <GeneralSettings key={`${project.id}-${project.key}`} project={project} readOnly={readOnly} />
        <StatesEditor project={project} readOnly={readOnly} />
        <ProjectMembers project={project} />
        {isAdmin && <DangerZone project={project} />}
      </div>
    </>
  )
}
