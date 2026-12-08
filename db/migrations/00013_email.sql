-- +goose Up
-- An invite may name the address it was sent to.
ALTER TABLE invites ADD COLUMN email text;

-- Password reset links: the token is stored as a hash, one hour to use it.
CREATE TABLE password_resets (
    id         uuid        PRIMARY KEY DEFAULT uuidv7(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash bytea       NOT NULL UNIQUE,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);
CREATE INDEX password_resets_user ON password_resets (user_id);

-- Outgoing email. The rendered bodies are kept until the message is sent,
-- failed for good or canceled, so every retry sends the same message.
CREATE TABLE email_messages (
    id                uuid        PRIMARY KEY DEFAULT uuidv7(),
    kind              text        NOT NULL CHECK (kind IN ('invite', 'password_reset')),
    recipient         text        NOT NULL,
    subject           text        NOT NULL,
    body_text         text,
    body_html         text,
    invite_id         uuid        REFERENCES invites (id) ON DELETE CASCADE,
    password_reset_id uuid        REFERENCES password_resets (id) ON DELETE CASCADE,
    status            text        NOT NULL CHECK (status IN ('pending', 'retrying', 'sent', 'failed', 'canceled')),
    attempts          integer     NOT NULL DEFAULT 0,
    last_error        text,
    created_at        timestamptz NOT NULL,
    last_attempt_at   timestamptz,
    next_attempt_at   timestamptz,
    finished_at       timestamptz,
    -- An invite email points to its invite, a reset email to its reset.
    CHECK ((kind = 'invite' AND invite_id IS NOT NULL AND password_reset_id IS NULL)
        OR (kind = 'password_reset' AND password_reset_id IS NOT NULL AND invite_id IS NULL))
);
CREATE INDEX email_messages_invite ON email_messages (invite_id) WHERE invite_id IS NOT NULL;
CREATE INDEX email_messages_password_reset ON email_messages (password_reset_id) WHERE password_reset_id IS NOT NULL;
CREATE INDEX email_messages_finished ON email_messages (finished_at) WHERE finished_at IS NOT NULL;

-- +goose Down
DROP TABLE email_messages;
DROP TABLE password_resets;
ALTER TABLE invites DROP COLUMN email;
