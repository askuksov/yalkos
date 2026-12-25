-- name: BackfillIssueSubscriptions :exec
-- Subscribes the creator, the assignee and every comment author of the
-- project's issues, soft-deleted ones included. One reason per person, the
-- first of those; an existing row, an unfollow included, stays as it is. The
-- migration that created the table runs the same statement for all projects.
INSERT INTO issue_subscriptions (issue_id, user_id, reason, subscribed, created_at, updated_at)
SELECT DISTINCT ON (s.issue_id, s.user_id) s.issue_id, s.user_id, s.reason, true, now(), now()
FROM (
    SELECT i.id AS issue_id, i.creator_id AS user_id, 'creator' AS reason, 1 AS rank
    FROM issues i
    WHERE i.project_id = @project_id
    UNION ALL
    SELECT i.id, i.assignee_id, 'assignee', 2
    FROM issues i
    WHERE i.project_id = @project_id AND i.assignee_id IS NOT NULL
    UNION ALL
    SELECT c.issue_id, c.author_id, 'comment', 3
    FROM comments c
    JOIN issues i ON i.id = c.issue_id
    WHERE i.project_id = @project_id
) s
ORDER BY s.issue_id, s.user_id, s.rank
ON CONFLICT DO NOTHING;

-- name: SubscribeToIssue :exec
-- Subscribes people to an issue, each with their own reason; ids that are no
-- user are skipped. An existing row, an unfollow included, stays as it is.
INSERT INTO issue_subscriptions (issue_id, user_id, reason, subscribed, created_at, updated_at)
SELECT @issue_id, s.user_id, s.reason, true, @now, @now
FROM ROWS FROM (unnest(@user_ids::uuid[]), unnest(@reasons::text[])) AS s (user_id, reason)
JOIN users u ON u.id = s.user_id
ON CONFLICT DO NOTHING;

-- name: IssueFollowers :many
-- The people following an issue; those who unfollowed are left out.
SELECT user_id FROM issue_subscriptions WHERE issue_id = $1 AND subscribed;

-- name: ActiveUserIDs :many
-- Of the given ids, the users that exist and are not disabled.
SELECT id FROM users WHERE id = ANY(@ids::uuid[]) AND NOT disabled;

-- name: NotificationPrefsOf :many
SELECT user_id, category, target, enabled FROM notification_prefs WHERE user_id = ANY(@user_ids::uuid[]);

-- name: NotificationChannelsOf :many
SELECT id, user_id FROM notification_channels WHERE user_id = ANY(@user_ids::uuid[]) ORDER BY created_at, id;

-- name: NotifyIssue :one
-- What a new issue's notifications are built from.
SELECT creator_id, assignee_id, description FROM issues WHERE id = $1;

-- name: NotifyIssueProject :one
-- The project whose visibility decides who a change of the issue may reach.
SELECT project_id FROM issues WHERE id = $1;

-- name: NotifyComment :one
-- What a comment's notifications are built from.
SELECT issue_id, author_id, body FROM comments WHERE id = $1;

-- name: InsertNotification :exec
INSERT INTO notifications (user_id, issue_id, comment_id, kind, actor_id, via, data, created_at, dispatched_at)
VALUES (@user_id, @issue_id, @comment_id, @kind, @actor_id, @via, @data, @created_at, @dispatched_at);

-- name: InboxPage :many
-- One row per issue that has notifications for the person, newest first: the
-- issue's newest notification and how many it has, how many are unread.
-- Soft-deleted issues are left out, and so are the kinds listed in
-- hidden_kinds (categories the person turned the inbox off for) and the
-- issues of projects the person cannot see now: those stay stored and come
-- back with access. after_at/after_issue is the keyset cursor (both NULL on
-- the first page).
WITH mine AS (
    SELECT n.id, n.issue_id, n.kind, n.actor_id, n.via, n.data, n.created_at, n.read_at
    FROM notifications n
    JOIN issues i ON i.id = n.issue_id AND i.deleted_at IS NULL
    JOIN projects p ON p.id = i.project_id
    JOIN users u ON u.id = n.user_id
    WHERE n.user_id = @user_id AND n.kind <> ALL(@hidden_kinds::text[])
      AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'))
), totals AS (
    SELECT issue_id, count(*) AS total, count(*) FILTER (WHERE read_at IS NULL) AS unread
    FROM mine
    GROUP BY issue_id
), latest AS (
    SELECT DISTINCT ON (issue_id) id, issue_id, kind, actor_id, via, data, created_at, read_at
    FROM mine
    ORDER BY issue_id, created_at DESC, id DESC
)
SELECT l.id, l.issue_id, l.kind, l.actor_id, l.via, l.data, l.created_at, l.read_at, t.total, t.unread
FROM latest l
JOIN totals t ON t.issue_id = l.issue_id
WHERE (NOT @unread_only::boolean OR t.unread > 0)
  AND (sqlc.narg(after_at)::timestamptz IS NULL OR (l.created_at, l.issue_id) < (sqlc.narg(after_at)::timestamptz, sqlc.narg(after_issue)::uuid))
ORDER BY l.created_at DESC, l.issue_id DESC
LIMIT @lim;

-- name: InboxUnreadCount :one
-- The issues with at least one unread notification in the inbox.
SELECT count(DISTINCT n.issue_id)
FROM notifications n
JOIN issues i ON i.id = n.issue_id AND i.deleted_at IS NULL
JOIN projects p ON p.id = i.project_id
JOIN users u ON u.id = n.user_id
WHERE n.user_id = @user_id AND n.read_at IS NULL AND n.kind <> ALL(@hidden_kinds::text[])
  AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'));

-- name: MarkIssueNotificationsRead :exec
-- Reads what the inbox shows: rows of categories whose inbox is off (they go
-- by email or to a channel only), of deleted issues and of projects the
-- person cannot see stay unread.
-- The rows are locked in id order, as every update of several notifications
-- does, so that two of them never wait on each other.
WITH target AS (
    SELECT n.id FROM notifications n
    WHERE n.user_id = @user_id AND n.issue_id = @issue_id AND n.read_at IS NULL
      AND n.kind <> ALL(@hidden_kinds::text[])
      AND n.issue_id IN (
        SELECT i.id FROM issues i
        JOIN projects p ON p.id = i.project_id
        JOIN users u ON u.id = @user_id
        WHERE i.deleted_at IS NULL AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin')))
    ORDER BY n.id
    FOR UPDATE OF n
)
UPDATE notifications SET read_at = @now WHERE id IN (SELECT id FROM target);

-- name: MarkAllNotificationsRead :exec
-- Reads what the inbox shows, like MarkIssueNotificationsRead, and locks the
-- rows in the same order.
WITH target AS (
    SELECT n.id FROM notifications n
    WHERE n.user_id = @user_id AND n.read_at IS NULL
      AND n.kind <> ALL(@hidden_kinds::text[])
      AND n.issue_id IN (
        SELECT i.id FROM issues i
        JOIN projects p ON p.id = i.project_id
        JOIN users u ON u.id = @user_id
        WHERE i.deleted_at IS NULL AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin')))
    ORDER BY n.id
    FOR UPDATE OF n
)
UPDATE notifications SET read_at = @now WHERE id IN (SELECT id FROM target);

-- name: MarkLatestNotificationUnread :exec
-- Only the newest notification of the issue becomes unread again; nothing
-- changes for an issue of a project the person cannot see.
UPDATE notifications SET read_at = NULL
WHERE id = (
    SELECT n.id FROM notifications n
    JOIN issues i ON i.id = n.issue_id
    JOIN projects p ON p.id = i.project_id
    JOIN users u ON u.id = n.user_id
    WHERE n.user_id = @user_id AND n.issue_id = @issue_id AND n.kind <> ALL(@hidden_kinds::text[])
      AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'))
    ORDER BY n.created_at DESC, n.id DESC
    LIMIT 1
);

-- name: FollowedIssues :many
-- Of the given issues, those the person follows.
SELECT issue_id FROM issue_subscriptions
WHERE user_id = @user_id AND issue_id = ANY(@issue_ids::uuid[]) AND subscribed;

-- name: FollowIssue :execrows
-- Follows a live issue by hand; no row is written for a missing or deleted
-- one, nor for one of a project the person cannot see.
INSERT INTO issue_subscriptions (issue_id, user_id, reason, subscribed, created_at, updated_at)
SELECT i.id, u.id, 'manual', true, @now, @now
FROM issues i
JOIN projects p ON p.id = i.project_id
JOIN users u ON u.id = @user_id
WHERE i.id = @issue_id AND i.deleted_at IS NULL
  AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'))
ON CONFLICT (issue_id, user_id) DO UPDATE SET reason = 'manual', subscribed = true, updated_at = @now;

-- name: UnfollowIssue :execrows
-- Unfollows a live issue. The row is kept, or written when the person never
-- followed, so that the automatic rules do not subscribe them again. An
-- issue of a project the person cannot see is left alone, like a missing one.
INSERT INTO issue_subscriptions (issue_id, user_id, reason, subscribed, created_at, updated_at)
SELECT i.id, u.id, 'manual', false, @now, @now
FROM issues i
JOIN projects p ON p.id = i.project_id
JOIN users u ON u.id = @user_id
WHERE i.id = @issue_id AND i.deleted_at IS NULL
  AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'))
ON CONFLICT (issue_id, user_id) DO UPDATE SET subscribed = false, updated_at = @now;

-- name: UpsertNotificationPref :exec
INSERT INTO notification_prefs (user_id, category, target, enabled)
VALUES (@user_id, @category, @target, @enabled)
ON CONFLICT (user_id, category, target) DO UPDATE SET enabled = EXCLUDED.enabled;

-- name: DeleteNotificationPref :exec
DELETE FROM notification_prefs WHERE user_id = @user_id AND category = @category AND target = @target;

-- name: LockUserChannels :exec
-- Serializes the changes of one person's channel list, so that the limit holds.
SELECT pg_advisory_xact_lock(hashtextextended('notification_channels:' || @user_id::text, 0));

-- name: ListChannels :many
SELECT id, kind, name, config, last_success_at, last_error_at, last_error, created_at
FROM notification_channels WHERE user_id = @user_id ORDER BY created_at, id;

-- name: GetChannel :one
SELECT id, kind, name, config, last_success_at, last_error_at, last_error, created_at
FROM notification_channels WHERE id = @id AND user_id = @user_id;

-- name: CountChannels :one
SELECT count(*) FROM notification_channels WHERE user_id = @user_id;

-- name: InsertChannel :one
INSERT INTO notification_channels (user_id, kind, name, config, created_at, updated_at)
VALUES (@user_id, @kind, @name, @config, @now, @now)
RETURNING id, kind, name, config, last_success_at, last_error_at, last_error, created_at;

-- name: RenameChannel :one
UPDATE notification_channels SET name = @name, updated_at = @now
WHERE id = @id AND user_id = @user_id
RETURNING id, kind, name, config, last_success_at, last_error_at, last_error, created_at;

-- name: DeleteChannel :execrows
DELETE FROM notification_channels WHERE id = @id AND user_id = @user_id;

-- name: DeleteChannelPrefs :exec
DELETE FROM notification_prefs WHERE user_id = @user_id AND target = @target;

-- name: ChannelSucceeded :exec
UPDATE notification_channels SET last_success_at = @now WHERE id = @id;

-- name: ChannelFailed :exec
UPDATE notification_channels SET last_error_at = @now, last_error = @error WHERE id = @id;

-- name: DeleteTelegramLinkCodes :exec
-- Drops the person's earlier codes, and every code that has expired.
DELETE FROM telegram_link_codes WHERE user_id = @user_id OR expires_at <= @now;

-- name: InsertTelegramLinkCode :exec
INSERT INTO telegram_link_codes (code_hash, user_id, expires_at) VALUES (@code_hash, @user_id, @expires_at);

-- name: ConsumeTelegramLinkCode :one
-- A code works once, until it expires.
DELETE FROM telegram_link_codes WHERE code_hash = @code_hash AND expires_at > @now RETURNING user_id;

-- name: TelegramChannelOfChat :one
SELECT id FROM notification_channels
WHERE user_id = @user_id AND kind = 'telegram' AND config->>'chat_id' = @chat_id::text;

-- name: DeleteTelegramChannelsOfChat :many
DELETE FROM notification_channels
WHERE kind = 'telegram' AND config->>'chat_id' = @chat_id::text
RETURNING id, user_id;

-- name: TelegramOffset :one
SELECT update_offset FROM telegram_state WHERE id = 1;

-- name: SetTelegramOffset :exec
INSERT INTO telegram_state (id, update_offset) VALUES (1, @update_offset)
ON CONFLICT (id) DO UPDATE SET update_offset = GREATEST(telegram_state.update_offset, EXCLUDED.update_offset);

-- name: LockNotificationBatch :exec
-- Serializes the batches of one person.
SELECT pg_advisory_xact_lock(hashtextextended('notification_batch:' || @user_id::text, 0));

-- name: UndispatchedNotifications :many
-- The person's notifications not handed to email and channels yet, oldest
-- first, with what a message about them shows. Deleted issues and issues of
-- projects the person cannot see now (visible false) are included: the batch
-- drops their notifications.
SELECT n.id, n.issue_id, n.kind, n.via, n.data, n.created_at, n.read_at,
    i.title, i.number, p.key AS project_key, (i.deleted_at IS NOT NULL)::boolean AS issue_deleted,
    can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'))::boolean AS visible,
    a.name AS actor_name
FROM notifications n
JOIN issues i ON i.id = n.issue_id
JOIN projects p ON p.id = i.project_id
JOIN users u ON u.id = n.user_id
LEFT JOIN users a ON a.id = n.actor_id
WHERE n.user_id = @user_id AND n.dispatched_at IS NULL
ORDER BY n.created_at, n.id;

-- name: NotificationRecipient :one
-- Held until the batch commits: disabling the person waits for the batch,
-- and the cancel of the person's unsent email that follows sees its message.
SELECT email, name, disabled FROM users WHERE id = $1 FOR SHARE;

-- name: MarkNotificationsDispatched :exec
-- Locks the rows in id order, like the reads of the inbox.
WITH target AS (
    SELECT id FROM notifications
    WHERE id = ANY(@ids::uuid[]) AND dispatched_at IS NULL
    ORDER BY id
    FOR UPDATE
)
UPDATE notifications SET dispatched_at = @now WHERE id IN (SELECT id FROM target);

-- name: HasUndispatchedNotifications :one
SELECT EXISTS (SELECT 1 FROM notifications WHERE user_id = @user_id AND dispatched_at IS NULL);

-- name: ChannelForSend :one
-- A channel of a disabled person is not sent to.
SELECT c.kind, c.config FROM notification_channels c
JOIN users u ON u.id = c.user_id
WHERE c.id = $1 AND NOT u.disabled;

-- name: ShareNotificationSchedule :exec
-- Held by a change that asks for a person's batch, until it commits.
SELECT pg_advisory_xact_lock_shared(@space::int, hashtext(@user_id::text));

-- name: TryLockNotificationSchedule :one
-- Taken by a batch about to end; false while a change that asked for the
-- person's batch has not committed yet.
SELECT pg_try_advisory_xact_lock(@space::int, hashtext(@user_id::text));

-- name: DueIssues :many
-- The open issues that are due tomorrow or became overdue within the last 7
-- days and have no notice yet for that, with the kind of notice to give.
-- Soft-deleted issues and issues in a completed or canceled state are left out.
SELECT i.id, i.due_date, i.assignee_id,
    CASE WHEN i.due_date < sqlc.arg(today)::date THEN 'overdue' ELSE 'due_soon' END::text AS kind
FROM issues i
JOIN states s ON s.project_id = i.project_id AND s.id = i.state_id
WHERE i.deleted_at IS NULL AND s.type NOT IN ('completed', 'canceled')
  AND ((i.due_date < sqlc.arg(today)::date AND i.due_date >= sqlc.arg(today)::date - 7)
       OR i.due_date = sqlc.arg(today)::date + 1)
  AND NOT EXISTS (
    SELECT 1 FROM issue_due_notices d
    WHERE d.issue_id = i.id AND d.due_date = i.due_date
      AND d.kind = CASE WHEN i.due_date < sqlc.arg(today)::date THEN 'overdue' ELSE 'due_soon' END)
ORDER BY i.due_date, i.id;

-- name: LockOpenDueIssue :one
-- The issue's due date, assignee and project as they are now, locked until
-- the transaction ends; no row when it was deleted or finished meanwhile.
SELECT i.due_date, i.assignee_id, i.project_id
FROM issues i
JOIN states s ON s.project_id = i.project_id AND s.id = i.state_id
WHERE i.id = @id AND i.deleted_at IS NULL AND s.type NOT IN ('completed', 'canceled')
FOR SHARE OF i;

-- name: InsertDueNotice :execrows
-- Records that the issue's people were told about its due date; 0 rows when
-- they already were.
INSERT INTO issue_due_notices (issue_id, due_date, kind) VALUES (@issue_id, @due_date, @kind)
ON CONFLICT DO NOTHING;

-- name: DeleteOldReadNotifications :execrows
DELETE FROM notifications WHERE read_at < @before;

-- name: DeleteExpiredLinkCodes :execrows
DELETE FROM telegram_link_codes WHERE expires_at <= @now;
