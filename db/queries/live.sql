-- name: LiveNotify :exec
-- Delivered to listeners when the transaction commits, never when it rolls back.
SELECT pg_notify('yalkos_live', @payload::text);

-- name: LiveCommentIssue :one
SELECT issue_id FROM comments WHERE id = $1;

-- name: LiveUserNames :many
SELECT id, name FROM users WHERE id = ANY(@ids::uuid[]);
