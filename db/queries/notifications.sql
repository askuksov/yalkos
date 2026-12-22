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
