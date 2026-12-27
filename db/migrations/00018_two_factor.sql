-- +goose Up
-- totp_secret and totp_pending_secret hold the authenticator secret sealed
-- with the instance's secret key. A pending secret waits for its first code.
-- totp_last_step is the time step of the last accepted code: no code is
-- accepted twice.
ALTER TABLE users
    ADD COLUMN totp_secret         bytea,
    ADD COLUMN totp_enabled_at     timestamptz,
    ADD COLUMN totp_last_step      bigint,
    ADD COLUMN totp_pending_secret bytea,
    ADD CONSTRAINT users_totp_check CHECK ((totp_secret IS NULL) = (totp_enabled_at IS NULL));

-- One-time codes for a lost authenticator; only a keyed hash is stored.
CREATE TABLE recovery_codes (
    id        uuid        PRIMARY KEY DEFAULT uuidv7(),
    user_id   uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash bytea       NOT NULL UNIQUE,
    used_at   timestamptz
);
CREATE INDEX recovery_codes_user ON recovery_codes (user_id);

-- A sign-in that passed the password and waits for the code.
CREATE TABLE two_factor_challenges (
    token_hash      bytea       PRIMARY KEY,
    user_id         uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at      timestamptz NOT NULL,
    expires_at      timestamptz NOT NULL,
    failed_attempts int         NOT NULL DEFAULT 0
);
CREATE INDEX two_factor_challenges_user ON two_factor_challenges (user_id);

ALTER TABLE workspaces ADD COLUMN require_two_factor boolean NOT NULL DEFAULT false;

-- A security notice email points to no invite and no reset.
ALTER TABLE email_messages DROP CONSTRAINT email_messages_kind_check;
ALTER TABLE email_messages DROP CONSTRAINT email_messages_check;
ALTER TABLE email_messages ADD CONSTRAINT email_messages_kind_check
    CHECK (kind IN ('invite', 'password_reset', 'notification', 'security'));
ALTER TABLE email_messages ADD CONSTRAINT email_messages_check
    CHECK ((kind = 'invite' AND invite_id IS NOT NULL AND password_reset_id IS NULL)
        OR (kind = 'password_reset' AND password_reset_id IS NOT NULL AND invite_id IS NULL)
        OR (kind IN ('notification', 'security') AND invite_id IS NULL AND password_reset_id IS NULL));

-- +goose Down
DELETE FROM email_messages WHERE kind = 'security';
ALTER TABLE email_messages DROP CONSTRAINT email_messages_check;
ALTER TABLE email_messages DROP CONSTRAINT email_messages_kind_check;
ALTER TABLE email_messages ADD CONSTRAINT email_messages_kind_check
    CHECK (kind IN ('invite', 'password_reset', 'notification'));
ALTER TABLE email_messages ADD CONSTRAINT email_messages_check
    CHECK ((kind = 'invite' AND invite_id IS NOT NULL AND password_reset_id IS NULL)
        OR (kind = 'password_reset' AND password_reset_id IS NOT NULL AND invite_id IS NULL)
        OR (kind = 'notification' AND invite_id IS NULL AND password_reset_id IS NULL));
ALTER TABLE workspaces DROP COLUMN require_two_factor;
DROP TABLE two_factor_challenges;
DROP TABLE recovery_codes;
ALTER TABLE users
    DROP CONSTRAINT users_totp_check,
    DROP COLUMN totp_secret,
    DROP COLUMN totp_enabled_at,
    DROP COLUMN totp_last_step,
    DROP COLUMN totp_pending_secret;
