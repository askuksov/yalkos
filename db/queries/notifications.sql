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

-- name: NotifyComment :one
-- What a comment's notifications are built from.
SELECT issue_id, author_id, body FROM comments WHERE id = $1;

-- name: InsertNotification :exec
INSERT INTO notifications (user_id, issue_id, comment_id, kind, actor_id, via, data, created_at, dispatched_at)
VALUES (@user_id, @issue_id, @comment_id, @kind, @actor_id, @via, @data, @created_at, @dispatched_at);
