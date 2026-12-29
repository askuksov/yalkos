-- name: SetPendingTOTP :exec
UPDATE users SET totp_pending_secret = sqlc.arg(secret) WHERE id = sqlc.arg(id);

-- name: ConfirmTOTP :exec
-- The pending secret becomes the secret. Replacing an authenticator keeps the
-- time two-factor authentication was first turned on.
UPDATE users
SET totp_secret = totp_pending_secret,
    totp_enabled_at = COALESCE(totp_enabled_at, sqlc.arg(now)::timestamptz),
    totp_last_step = sqlc.arg(step)::bigint,
    totp_pending_secret = NULL
WHERE id = sqlc.arg(id) AND totp_pending_secret IS NOT NULL;

-- name: SetTOTPLastStep :exec
UPDATE users SET totp_last_step = sqlc.arg(step)::bigint WHERE id = sqlc.arg(id);

-- name: ClearTOTP :exec
UPDATE users
SET totp_secret = NULL, totp_enabled_at = NULL, totp_last_step = NULL, totp_pending_secret = NULL
WHERE id = $1;

-- name: InsertRecoveryCode :exec
INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1, $2);

-- name: DeleteRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = $1;

-- name: MarkRecoveryCodeUsed :one
UPDATE recovery_codes SET used_at = sqlc.arg(now)::timestamptz
WHERE user_id = sqlc.arg(user_id) AND code_hash = sqlc.arg(code_hash) AND used_at IS NULL
RETURNING id;

-- name: CountRecoveryCodesLeft :one
SELECT count(*) FROM recovery_codes WHERE user_id = $1 AND used_at IS NULL;

-- name: CreateChallenge :exec
INSERT INTO two_factor_challenges (token_hash, user_id, created_at, expires_at)
VALUES ($1, $2, $3, $4);

-- name: GetChallengeForUpdate :one
SELECT * FROM two_factor_challenges WHERE token_hash = $1 FOR UPDATE;

-- name: FailChallenge :one
UPDATE two_factor_challenges SET failed_attempts = failed_attempts + 1
WHERE token_hash = $1
RETURNING failed_attempts;

-- name: DeleteChallenge :exec
DELETE FROM two_factor_challenges WHERE token_hash = $1;

-- name: DeleteUserChallenges :exec
DELETE FROM two_factor_challenges WHERE user_id = $1;

-- name: DeleteExpiredChallenges :exec
-- Rows another transaction holds are left for a later run instead of waited on.
DELETE FROM two_factor_challenges WHERE token_hash IN (
    SELECT token_hash FROM two_factor_challenges
    WHERE expires_at <= sqlc.arg(now)::timestamptz
    FOR UPDATE SKIP LOCKED
);

-- name: AnyTwoFactorEnabled :one
SELECT EXISTS (SELECT 1 FROM users WHERE totp_enabled_at IS NOT NULL);

-- name: OneEnabledTOTP :one
SELECT id, totp_secret FROM users WHERE totp_enabled_at IS NOT NULL ORDER BY id LIMIT 1;

-- name: ListTwoFactorUsers :many
-- Everyone with two-factor authentication on or being set up.
SELECT * FROM users
WHERE totp_enabled_at IS NOT NULL OR totp_pending_secret IS NOT NULL
ORDER BY created_at, id;
