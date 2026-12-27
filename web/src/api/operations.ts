import { graphql } from '../gql'

export const SetupStatusQuery = graphql(`
  query SetupStatus {
    setupStatus { needed emailEnabled }
  }
`)

export const ViewerQuery = graphql(`
  query Viewer {
    viewer { id name email role }
    twoFactorStatus { setupRequired }
  }
`)

export const SetupMutation = graphql(`
  mutation Setup($input: SetupInput!) {
    setup(input: $input) { id }
  }
`)

export const LoginMutation = graphql(`
  mutation Login($email: String!, $password: String!) {
    login(email: $email, password: $password) { user { id } twoFactorChallenge }
  }
`)

export const VerifyTwoFactorMutation = graphql(`
  mutation VerifyTwoFactor($challenge: String!, $code: String!) {
    verifyTwoFactor(challenge: $challenge, code: $code) { user { id } recoveryCodesLeft }
  }
`)

export const LogoutMutation = graphql(`
  mutation Logout {
    logout
  }
`)

export const AcceptInviteMutation = graphql(`
  mutation AcceptInvite($input: AcceptInviteInput!) {
    acceptInvite(input: $input) { id }
  }
`)

export const InviteByTokenQuery = graphql(`
  query InviteByToken($token: String!) {
    invite(token: $token) { email role expiresAt }
  }
`)

export const RequestPasswordResetMutation = graphql(`
  mutation RequestPasswordReset($email: String!) {
    requestPasswordReset(email: $email)
  }
`)

export const PasswordResetQuery = graphql(`
  query PasswordReset($token: String!) {
    passwordReset(token: $token)
  }
`)

export const ResetPasswordMutation = graphql(`
  mutation ResetPassword($token: String!, $password: String!) {
    resetPassword(token: $token, password: $password) { user { id } twoFactorChallenge }
  }
`)

export const MembersQuery = graphql(`
  query Members {
    members { id name email role disabled twoFactorEnabled }
  }
`)

export const InvitesQuery = graphql(`
  query Invites {
    invites { id role createdAt expiresAt email emailStatus emailError }
  }
`)

export const CreateInviteMutation = graphql(`
  mutation CreateInvite($role: Role!, $days: Int, $email: String) {
    createInvite(role: $role, expiresInDays: $days, email: $email) { url emailQueued invite { id } }
  }
`)

export const RevokeInviteMutation = graphql(`
  mutation RevokeInvite($id: ID!) {
    revokeInvite(id: $id)
  }
`)

export const SetTwoFactorRequiredMutation = graphql(`
  mutation SetTwoFactorRequired($required: Boolean!) {
    setTwoFactorRequired(required: $required) { required }
  }
`)

export const UpdateMemberRoleMutation = graphql(`
  mutation UpdateMemberRole($userId: ID!, $role: Role!) {
    updateMemberRole(userId: $userId, role: $role) { id role }
  }
`)

export const SetMemberDisabledMutation = graphql(`
  mutation SetMemberDisabled($userId: ID!, $disabled: Boolean!) {
    setMemberDisabled(userId: $userId, disabled: $disabled) { id disabled }
  }
`)

export const ApiKeysQuery = graphql(`
  query ApiKeys {
    apiKeys { id name displayPrefix createdAt lastUsedAt }
  }
`)

export const CreateApiKeyMutation = graphql(`
  mutation CreateApiKey($name: String!) {
    createApiKey(name: $name) { key apiKey { id } }
  }
`)

export const RevokeApiKeyMutation = graphql(`
  mutation RevokeApiKey($id: ID!) {
    revokeApiKey(id: $id)
  }
`)

export const EmailSettingsQuery = graphql(`
  query EmailSettings {
    emailSettings { enabled host port tls usernameSet from baseUrl baseUrlIsLocal }
  }
`)

export const SendTestEmailMutation = graphql(`
  mutation SendTestEmail {
    sendTestEmail { ok sentTo error }
  }
`)

export const ProjectsQuery = graphql(`
  query Projects($includeArchived: Boolean) {
    projects(includeArchived: $includeArchived, first: 250) {
      nodes { id key name icon color archivedAt isMember visibility }
    }
  }
`)

export const ProjectQuery = graphql(`
  query Project($id: String!) {
    project(id: $id) {
      id key name description icon color archivedAt isMember visibility
      states { id name type color position isDefault }
      members { id name }
    }
  }
`)

export const WebhookDeliveryFields = graphql(`
  fragment WebhookDeliveryFields on WebhookDelivery {
    id resource action entityId status attempts responseStatus error durationMs
    createdAt lastAttemptAt nextAttemptAt
  }
`)

export const WebhookFields = graphql(`
  fragment WebhookFields on Webhook {
    id name url secret enabled disabledReason disabledAt resources
    project { id key name }
    createdAt updatedAt
  }
`)

// The list shows only the latest delivery per webhook: a long delivery list per webhook would exceed the query cost budget.
export const WebhooksQuery = graphql(`
  query Webhooks {
    webhooks {
      id name url enabled disabledReason resources
      project { id key }
      deliveries(first: 1) { ...WebhookDeliveryFields }
    }
  }
`)

export const WebhookQuery = graphql(`
  query Webhook($id: ID!) {
    webhook(id: $id) {
      ...WebhookFields
      deliveries(first: 50) { ...WebhookDeliveryFields }
    }
  }
`)

export const CreateWebhookMutation = graphql(`
  mutation CreateWebhook($input: CreateWebhookInput!) {
    createWebhook(input: $input) { id }
  }
`)

export const UpdateWebhookMutation = graphql(`
  mutation UpdateWebhook($id: ID!, $input: UpdateWebhookInput!) {
    updateWebhook(id: $id, input: $input) { ...WebhookFields }
  }
`)

export const DeleteWebhookMutation = graphql(`
  mutation DeleteWebhook($id: ID!) {
    deleteWebhook(id: $id)
  }
`)

export const RotateWebhookSecretMutation = graphql(`
  mutation RotateWebhookSecret($id: ID!) {
    rotateWebhookSecret(id: $id) { id secret }
  }
`)

export const TestWebhookMutation = graphql(`
  mutation TestWebhook($id: ID!) {
    testWebhook(id: $id) { ...WebhookDeliveryFields }
  }
`)

export const InboxQuery = graphql(`
  query Inbox($first: Int, $after: String, $unreadOnly: Boolean) {
    inbox(first: $first, after: $after, unreadOnly: $unreadOnly) {
      nodes {
        unreadCount
        count
        issue { id identifier title }
        latest { id kind via fromState toState excerpt dueDate createdAt readAt actor { id name } }
      }
      pageInfo { hasNextPage endCursor }
    }
  }
`)

export const InboxUnreadCountQuery = graphql(`
  query InboxUnreadCount {
    inboxUnreadCount
  }
`)

export const MarkInboxReadMutation = graphql(`
  mutation MarkInboxRead($issueId: ID!) {
    markInboxRead(issueId: $issueId)
  }
`)

export const MarkInboxUnreadMutation = graphql(`
  mutation MarkInboxUnread($issueId: ID!) {
    markInboxUnread(issueId: $issueId)
  }
`)

export const MarkAllInboxReadMutation = graphql(`
  mutation MarkAllInboxRead {
    markAllInboxRead
  }
`)

export const SubscribeToIssueMutation = graphql(`
  mutation SubscribeToIssue($issueId: ID!) {
    subscribeToIssue(issueId: $issueId) { id viewerSubscribed }
  }
`)

export const UnsubscribeFromIssueMutation = graphql(`
  mutation UnsubscribeFromIssue($issueId: ID!) {
    unsubscribeFromIssue(issueId: $issueId) { id viewerSubscribed }
  }
`)

export const NotificationSettingsQuery = graphql(`
  query NotificationSettings {
    notificationSettings {
      emailAvailable
      prefs { category target enabled }
    }
  }
`)

export const SetNotificationPrefMutation = graphql(`
  mutation SetNotificationPref($category: NotificationCategory!, $target: String!, $enabled: Boolean!) {
    setNotificationPref(category: $category, target: $target, enabled: $enabled) { category target enabled }
  }
`)

export const NotificationChannelsQuery = graphql(`
  query NotificationChannels {
    notificationChannels { id kind name target lastSuccessAt lastErrorAt lastError createdAt }
  }
`)

export const CreateNotificationChannelMutation = graphql(`
  mutation CreateNotificationChannel($input: CreateNotificationChannelInput!) {
    createNotificationChannel(input: $input) {
      secret
      channel { id kind name target lastSuccessAt lastErrorAt lastError createdAt }
    }
  }
`)

export const RenameNotificationChannelMutation = graphql(`
  mutation RenameNotificationChannel($id: ID!, $name: String!) {
    renameNotificationChannel(id: $id, name: $name) { id name }
  }
`)

export const DeleteNotificationChannelMutation = graphql(`
  mutation DeleteNotificationChannel($id: ID!) {
    deleteNotificationChannel(id: $id)
  }
`)

export const TestNotificationChannelMutation = graphql(`
  mutation TestNotificationChannel($id: ID!) {
    testNotificationChannel(id: $id) { ok error }
  }
`)

export const TelegramQuery = graphql(`
  query Telegram {
    telegram { configured botUsername }
  }
`)

export const CreateTelegramLinkMutation = graphql(`
  mutation CreateTelegramLink {
    createTelegramLink
  }
`)

export const TwoFactorStatusQuery = graphql(`
  query TwoFactorStatus {
    twoFactorStatus { available enabled required recoveryCodesLeft }
  }
`)

export const StartTwoFactorSetupMutation = graphql(`
  mutation StartTwoFactorSetup($password: String!) {
    startTwoFactorSetup(password: $password) { secret otpauthUri }
  }
`)

export const ReplaceAuthenticatorMutation = graphql(`
  mutation ReplaceAuthenticator($password: String!, $code: String!) {
    replaceAuthenticator(password: $password, code: $code) { secret otpauthUri }
  }
`)

export const ConfirmTwoFactorSetupMutation = graphql(`
  mutation ConfirmTwoFactorSetup($code: String!) {
    confirmTwoFactorSetup(code: $code)
  }
`)

export const RegenerateRecoveryCodesMutation = graphql(`
  mutation RegenerateRecoveryCodes($code: String!) {
    regenerateRecoveryCodes(code: $code)
  }
`)

export const DisableTwoFactorMutation = graphql(`
  mutation DisableTwoFactor($password: String!, $code: String!) {
    disableTwoFactor(password: $password, code: $code)
  }
`)
