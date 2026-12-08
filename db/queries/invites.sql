-- name: CreateInvite :one
INSERT INTO invites (token_hash, role, created_by, expires_at, email)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: GetInviteForUpdate :one
SELECT * FROM invites WHERE token_hash = $1 FOR UPDATE;

-- name: MarkInviteUsed :exec
UPDATE invites SET used_at = sqlc.arg(now)::timestamptz, used_by = $2 WHERE id = $1;

-- name: ListActiveInvites :many
-- email_status and email_error come from the newest email of the invite;
-- both are empty when no email was queued.
SELECT i.id, i.role, i.email, i.created_at, i.expires_at,
    COALESCE(m.status, '')::text AS email_status,
    COALESCE(m.last_error, '')::text AS email_error
FROM invites i
LEFT JOIN LATERAL (
    SELECT status, last_error FROM email_messages
    WHERE invite_id = i.id
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) m ON true
WHERE i.used_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > sqlc.arg(now)::timestamptz
ORDER BY i.created_at DESC;

-- name: RevokeInvite :execrows
UPDATE invites SET revoked_at = now() WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL;

-- name: GetInvite :one
SELECT * FROM invites WHERE token_hash = $1;

-- name: RevokeInvitesByCreator :exec
UPDATE invites SET revoked_at = now()
WHERE created_by = $1 AND used_at IS NULL AND revoked_at IS NULL;
