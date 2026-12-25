import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Bell, Cable, ChevronDown, ChevronRight, CircleUser, Compass, Inbox, KeyRound, LogOut, Mail, Plus, Search, Tags, Users, Webhook } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { NavLink, useLocation, useNavigate } from 'react-router'

import { request } from '../api/client'
import { useIsAdmin, useProjects, useViewer } from '../api/hooks'
import { LogoutMutation } from '../api/operations'
import { startSession } from '../auth/session'
import { usePalette } from '../features/command/palette'
import { useInboxCount } from '../features/inbox/inbox'
import { useCreateIssue } from '../features/issues/createIssue'
import { ProjectIcon } from '../features/projects/ProjectIcon'
import { ProjectName } from '../features/projects/ProjectName'
import { compareNames } from '../i18n'
import { shortcutLabel } from '../lib/hotkeys'
import { ConnectionNote } from '../live/ConnectionNote'
import { Avatar } from '../ui/Avatar'
import { Kbd } from '../ui/Kbd'
import { Menu } from '../ui/Menu'
import s from './app.module.css'
import { ThemeSwitch } from './ThemeSwitch'

export function Sidebar() {
  const { t } = useTranslation(['common', 'issues', 'command', 'notifications'])
  const projects = useProjects()
  const isAdmin = useIsAdmin()
  const { pathname } = useLocation()
  const mine = (projects.data ?? []).filter((p) => p.isMember).sort((a, b) => compareNames(a.name, b.name))
  const [open, setOpen] = useState<Record<string, boolean>>({})
  const { openForPage } = useCreateIssue()
  const palette = usePalette()
  const unread = useInboxCount().data ?? 0

  return (
    <aside className={s.sidebar}>
      <div className={s.workspace}>{t('app.name')}</div>
      <button type="button" className={s.navButton} onClick={() => palette.open('root')}>
        <Search size={15} aria-hidden />
        <span className={s.navLabel}>{t('command:search')}</span>
        <Kbd>{shortcutLabel('mod+k')}</Kbd>
      </button>
      <button type="button" className={s.navButton} onClick={openForPage}>
        <Plus size={15} aria-hidden />
        <span className={s.navLabel}>{t('issues:create.button')}</span>
        <Kbd>C</Kbd>
      </button>
      <nav aria-label={t('nav.main')} className={s.nav}>
        <NavLink to="/inbox" className={s.navLink} aria-label={unread > 0 ? t('notifications:nav.inboxUnread', { count: unread }) : undefined}>
          <Inbox size={15} aria-hidden />
          <span className={s.navLabel}>{t('notifications:nav.inbox')}</span>
          {unread > 0 && <span className={s.badge} aria-hidden>{unread > 99 ? '99+' : unread}</span>}
        </NavLink>
        <NavLink to="/my-issues" className={s.navLink}>
          <CircleUser size={15} aria-hidden />
          <span className={s.navLabel}>{t('nav.myIssues')}</span>
        </NavLink>

        <div className={s.section}>{t('nav.projects')}</div>
        {mine.map((p) => {
          const base = `/p/${p.key}`
          const active = pathname === base || pathname.startsWith(`${base}/`)
          const expanded = open[p.id] ?? active
          return (
            <div key={p.id}>
              <div className={s.projectRow}>
                <button
                  type="button"
                  className={s.chevron}
                  aria-expanded={expanded}
                  aria-label={t('nav.expandProject', { name: p.name })}
                  onClick={() => setOpen({ ...open, [p.id]: !expanded })}
                >
                  {expanded ? <ChevronDown size={14} aria-hidden /> : <ChevronRight size={14} aria-hidden />}
                </button>
                <NavLink to={base} end className={s.navLink} style={{ flex: 1 }}>
                  <ProjectIcon project={p} />
                  <span className={s.navLabel}>
                    <ProjectName project={p} />
                  </span>
                  <span className={s.projectKey}>{p.key}</span>
                </NavLink>
              </div>
              {expanded && (
                <div className={s.sub}>
                  <NavLink to={base} end className={s.navLink}>
                    {t('nav.projectIssues')}
                  </NavLink>
                  <NavLink to={`${base}/milestones`} className={s.navLink}>
                    {t('nav.projectMilestones')}
                  </NavLink>
                  {/* Members of a private project add others in its settings. */}
                  {(isAdmin || p.visibility === 'PRIVATE') && (
                    <NavLink to={`${base}/settings`} className={s.navLink}>
                      {t('nav.projectSettings')}
                    </NavLink>
                  )}
                </div>
              )}
            </div>
          )
        })}
        <NavLink to="/projects" className={s.navLink}>
          <Compass size={15} aria-hidden />
          <span className={s.navLabel}>{t('nav.browseProjects')}</span>
        </NavLink>

        <div className={s.section}>{t('nav.settings')}</div>
        <NavLink to="/settings/members" className={s.navLink}>
          <Users size={15} aria-hidden />
          <span className={s.navLabel}>{t('nav.members')}</span>
        </NavLink>
        <NavLink to="/settings/labels" className={s.navLink}>
          <Tags size={15} aria-hidden />
          <span className={s.navLabel}>{t('nav.labels')}</span>
        </NavLink>
        <NavLink to="/settings/notifications" className={s.navLink}>
          <Bell size={15} aria-hidden />
          <span className={s.navLabel}>{t('notifications:nav.settings')}</span>
        </NavLink>
        <NavLink to="/settings/api-keys" className={s.navLink}>
          <KeyRound size={15} aria-hidden />
          <span className={s.navLabel}>{t('nav.apiKeys')}</span>
        </NavLink>
        {isAdmin && (
          <NavLink to="/settings/webhooks" className={s.navLink}>
            <Webhook size={15} aria-hidden />
            <span className={s.navLabel}>{t('nav.webhooks')}</span>
          </NavLink>
        )}
        {isAdmin && (
          <NavLink to="/settings/integrations" className={s.navLink}>
            <Cable size={15} aria-hidden />
            <span className={s.navLabel}>{t('nav.integrations')}</span>
          </NavLink>
        )}
        {isAdmin && (
          <NavLink to="/settings/email" className={s.navLink}>
            <Mail size={15} aria-hidden />
            <span className={s.navLabel}>{t('nav.email')}</span>
          </NavLink>
        )}
      </nav>
      <div className={s.spacer} />
      <ConnectionNote />
      <div className={s.userRow}>
        <UserMenu />
        <ThemeSwitch />
      </div>
    </aside>
  )
}

function UserMenu() {
  const { t } = useTranslation()
  const viewer = useViewer().data
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const [open, setOpen] = useState(false)
  const logout = useMutation({
    mutationFn: () => request(LogoutMutation),
    onSuccess: () => {
      startSession()
      qc.clear()
      navigate('/login', { replace: true })
    },
  })
  if (!viewer) return null
  return (
    <>
      <button ref={setAnchor} type="button" className={s.navButton} aria-haspopup="menu" onClick={() => setOpen(!open)}>
        <Avatar id={viewer.id} name={viewer.name} />
        <span className={s.navLabel} title={viewer.name}>{viewer.name}</span>
      </button>
      <Menu
        anchor={anchor}
        open={open}
        onClose={() => setOpen(false)}
        label={t('nav.userMenu')}
        items={[{ label: t('nav.logOut'), icon: <LogOut size={14} aria-hidden />, onSelect: () => logout.mutate() }]}
      />
    </>
  )
}
