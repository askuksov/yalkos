import { Navigate, type RouteObject } from 'react-router'

import { RequireAuth } from '../auth/RequireAuth'
import { InboxPage } from '../features/inbox/InboxPage'
import { LabelsSettingsPage } from '../features/labels/LabelsSettingsPage'
import { MilestonePage } from '../features/milestones/MilestonePage'
import { MilestonesPage } from '../features/milestones/MilestonesPage'
import { NotificationSettingsPage } from '../features/notifications/NotificationSettingsPage'
import { ApiKeysPage } from '../pages/ApiKeysPage'
import { EmailSettingsPage } from '../pages/EmailSettingsPage'
import { ForgotPasswordPage } from '../pages/ForgotPasswordPage'
import { IntegrationPage } from '../pages/IntegrationPage'
import { IntegrationsPage } from '../pages/IntegrationsPage'
import { InvitePage } from '../pages/InvitePage'
import { IssuePage } from '../pages/IssuePage'
import { LoginPage } from '../pages/LoginPage'
import { MembersPage } from '../pages/MembersPage'
import { MyIssuesPage } from '../pages/MyIssuesPage'
import { ProjectBoardPage } from '../pages/ProjectBoardPage'
import { ProjectIssuesPage } from '../pages/ProjectIssuesPage'
import { ProjectsPage } from '../pages/ProjectsPage'
import { ProjectSettingsPage } from '../pages/ProjectSettingsPage'
import { ResetPasswordPage } from '../pages/ResetPasswordPage'
import { SecurityPage } from '../pages/SecurityPage'
import { SetupPage } from '../pages/SetupPage'
import { TwoFactorRequiredPage } from '../pages/TwoFactorRequiredPage'
import { WebhookPage } from '../pages/WebhookPage'
import { WebhooksPage } from '../pages/WebhooksPage'
import { AdminOnly } from './AdminOnly'
import { AppShell } from './AppShell'
import { NotFound, ProjectRoute } from './ProjectRoute'
import { Root } from './Root'

export const routes: RouteObject[] = [
  {
    element: <Root />,
    children: [
      { path: '/setup', element: <SetupPage /> },
      { path: '/login', element: <LoginPage /> },
      { path: '/forgot-password', element: <ForgotPasswordPage /> },
      { path: '/reset-password/:token', element: <ResetPasswordPage /> },
      { path: '/invite/:token', element: <InvitePage /> },
      {
        // Outside the shell: no sidebar and no live stream until setup is done.
        path: '/two-factor-setup',
        element: (
          <RequireAuth>
            <TwoFactorRequiredPage />
          </RequireAuth>
        ),
      },
      {
        element: (
          <RequireAuth>
            <AppShell />
          </RequireAuth>
        ),
        children: [
          { index: true, element: <Navigate to="/my-issues" replace /> },
          { path: 'my-issues', element: <MyIssuesPage /> },
          { path: 'inbox', element: <InboxPage /> },
          {
            path: 'p/:key',
            element: <ProjectRoute />,
            children: [
              { index: true, element: <ProjectIssuesPage /> },
              { path: 'board', element: <ProjectBoardPage /> },
              { path: 'milestones', element: <MilestonesPage /> },
              { path: 'milestones/:id', element: <MilestonePage /> },
              { path: 'settings', element: <ProjectSettingsPage /> },
            ],
          },
          { path: 'projects', element: <ProjectsPage /> },
          { path: 'issue/:identifier', element: <IssuePage /> },
          { path: 'settings/members', element: <MembersPage /> },
          { path: 'settings/security', element: <SecurityPage /> },
          { path: 'settings/api-keys', element: <ApiKeysPage /> },
          { path: 'settings/notifications', element: <NotificationSettingsPage /> },
          { path: 'settings/labels', element: <LabelsSettingsPage /> },
          { path: 'settings/webhooks', element: <AdminOnly><WebhooksPage /></AdminOnly> },
          { path: 'settings/webhooks/:id', element: <AdminOnly><WebhookPage /></AdminOnly> },
          { path: 'settings/integrations', element: <AdminOnly><IntegrationsPage /></AdminOnly> },
          { path: 'settings/integrations/:id', element: <AdminOnly><IntegrationPage /></AdminOnly> },
          { path: 'settings/email', element: <AdminOnly><EmailSettingsPage /></AdminOnly> },
          { path: '*', element: <NotFound what="page" /> },
        ],
      },
    ],
  },
]
