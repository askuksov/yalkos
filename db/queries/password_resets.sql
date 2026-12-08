-- name: CreatePasswordReset :one
INSERT INTO password_resets (user_id, token_hash, created_at, expires_at)
VALUES ($1, $2, $3, $4)
RETURNING id;

-- name: GetPasswordReset :one
-- user_disabled tells whether the account may still use the link.
SELECT r.id, r.user_id, r.expires_at, r.used_at, u.disabled AS user_disabled
FROM password_resets r
JOIN users u ON u.id = r.user_id
WHERE r.token_hash = $1;

-- name: GetPasswordResetForUpdate :one
SELECT * FROM password_resets WHERE token_hash = $1 FOR UPDATE;

-- name: MarkPasswordResetUsed :exec
UPDATE password_resets SET used_at = sqlc.arg(now)::timestamptz WHERE id = $1;

-- name: DeleteUserPasswordResets :exec
-- Their waiting emails go with them (ON DELETE CASCADE).
DELETE FROM password_resets WHERE user_id = $1;

-- name: DeleteOtherPasswordResets :exec
DELETE FROM password_resets WHERE user_id = $1 AND id <> sqlc.arg(keep);
