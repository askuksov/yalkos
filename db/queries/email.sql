-- name: CreateEmailMessage :one
INSERT INTO email_messages (kind, recipient, subject, body_text, body_html, invite_id, password_reset_id, status, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8)
RETURNING id;

-- name: GetEmailForSend :one
-- live is false when the link of the message no longer works: its invite is
-- revoked, used or expired, or its password reset is used or expired. A
-- notification has no such link: it is live unless its address belongs to a
-- disabled person. A security email is always live: it tells what happened to
-- the account, whatever its state is now.
SELECT m.id, m.kind, m.recipient, m.subject, m.body_text, m.body_html, m.status,
    (CASE
        WHEN m.invite_id IS NOT NULL THEN COALESCE(
            i.used_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > sqlc.arg(now)::timestamptz, false)
        WHEN m.password_reset_id IS NOT NULL THEN COALESCE(
            r.used_at IS NULL AND r.expires_at > sqlc.arg(now)::timestamptz, false)
        WHEN m.kind = 'security' THEN true
        ELSE m.kind = 'notification' AND NOT EXISTS (
            SELECT 1 FROM users u WHERE u.disabled AND lower(u.email) = lower(m.recipient))
    END)::boolean AS live
FROM email_messages m
LEFT JOIN invites i ON i.id = m.invite_id
LEFT JOIN password_resets r ON r.id = m.password_reset_id
WHERE m.id = $1;

-- name: RecordEmailAttempt :execrows
-- A finished attempt (finished_at set) clears the bodies. A message canceled
-- or finished meanwhile is left as it is.
UPDATE email_messages SET
    status = sqlc.arg(status),
    attempts = sqlc.arg(attempts),
    last_error = sqlc.narg(last_error),
    last_attempt_at = sqlc.arg(attempted_at)::timestamptz,
    next_attempt_at = sqlc.narg(next_attempt_at),
    finished_at = sqlc.narg(finished_at),
    body_text = CASE WHEN sqlc.narg(finished_at)::timestamptz IS NULL THEN body_text END,
    body_html = CASE WHEN sqlc.narg(finished_at)::timestamptz IS NULL THEN body_html END
WHERE id = sqlc.arg(id) AND status IN ('pending', 'retrying');

-- name: CancelEmail :execrows
UPDATE email_messages
SET status = 'canceled', body_text = NULL, body_html = NULL, next_attempt_at = NULL,
    finished_at = sqlc.arg(now)::timestamptz
WHERE id = $1 AND status IN ('pending', 'retrying');

-- name: FailWaitingEmails :execrows
-- Fails every waiting message at once, with reason as its error.
UPDATE email_messages
SET status = 'failed', last_error = sqlc.arg(reason), body_text = NULL, body_html = NULL,
    next_attempt_at = NULL, finished_at = sqlc.arg(now)::timestamptz
WHERE status IN ('pending', 'retrying');

-- name: CancelInviteEmails :exec
UPDATE email_messages
SET status = 'canceled', body_text = NULL, body_html = NULL, next_attempt_at = NULL, finished_at = now()
WHERE invite_id = $1 AND status IN ('pending', 'retrying');

-- name: CancelInviteEmailsByCreator :exec
UPDATE email_messages m
SET status = 'canceled', body_text = NULL, body_html = NULL, next_attempt_at = NULL, finished_at = now()
FROM invites i
WHERE i.id = m.invite_id AND i.created_by = $1 AND m.status IN ('pending', 'retrying');

-- name: CancelNotificationEmailsTo :exec
-- Cancels the waiting notification emails to a user's address.
UPDATE email_messages m
SET status = 'canceled', body_text = NULL, body_html = NULL, next_attempt_at = NULL, finished_at = now()
FROM users u
WHERE u.id = $1 AND m.kind = 'notification' AND lower(m.recipient) = lower(u.email)
  AND m.status IN ('pending', 'retrying');

-- name: DeleteOldEmails :execrows
-- Rows of an invite that is still active stay, so the invite list shows how
-- its email went for the whole life of the invite.
DELETE FROM email_messages m
WHERE m.finished_at < sqlc.arg(cutoff)::timestamptz
  AND NOT EXISTS (
    SELECT 1 FROM invites i
    WHERE i.id = m.invite_id AND i.used_at IS NULL AND i.revoked_at IS NULL
      AND i.expires_at > sqlc.arg(now)::timestamptz);
