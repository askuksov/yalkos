-- +goose Up
-- Who follows an issue. subscribed = false records an unfollow: the
-- automatic rules never subscribe that person again.
CREATE TABLE issue_subscriptions (
    issue_id   uuid        NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    user_id    uuid        NOT NULL REFERENCES users (id),
    reason     text        NOT NULL CHECK (reason IN ('creator', 'assignee', 'mention', 'comment', 'manual')),
    subscribed boolean     NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (issue_id, user_id)
);

-- One row per event per recipient.
CREATE TABLE notifications (
    id            uuid        PRIMARY KEY DEFAULT uuidv7(),
    user_id       uuid        NOT NULL REFERENCES users (id),
    issue_id      uuid        NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    comment_id    uuid        REFERENCES comments (id) ON DELETE CASCADE,
    kind          text        NOT NULL CHECK (kind IN ('assigned', 'unassigned', 'mentioned', 'comment', 'state', 'due_soon', 'overdue')),
    -- NULL for the due-date events.
    actor_id      uuid        REFERENCES users (id),
    -- Where the change came from: web, mcp, api or cli.
    via           text,
    -- Small and kind-specific: the states, the comment excerpt, the due date.
    data          jsonb       NOT NULL DEFAULT '{}',
    created_at    timestamptz NOT NULL,
    read_at       timestamptz,
    -- Handed to the email/channel batch, or skipped.
    dispatched_at timestamptz
);
CREATE INDEX notifications_user ON notifications (user_id, read_at, created_at DESC);
-- The notifications the batches have not handed on yet.
CREATE INDEX notifications_undispatched ON notifications (user_id, created_at) WHERE dispatched_at IS NULL;

-- A person's own places to receive notifications besides the inbox and email.
CREATE TABLE notification_channels (
    id              uuid        PRIMARY KEY DEFAULT uuidv7(),
    user_id         uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind            text        NOT NULL CHECK (kind IN ('telegram', 'discord', 'ntfy', 'slack', 'webhook')),
    name            text        NOT NULL,
    config          jsonb       NOT NULL,
    last_success_at timestamptz,
    last_error_at   timestamptz,
    last_error      text,
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL
);
CREATE INDEX notification_channels_user ON notification_channels (user_id);

-- Only the differences from the defaults are stored. target is "inbox",
-- "email" or a channel id.
CREATE TABLE notification_prefs (
    user_id  uuid    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    category text    NOT NULL CHECK (category IN ('assignments', 'mentions', 'comments', 'states', 'due_dates')),
    target   text    NOT NULL,
    enabled  boolean NOT NULL,
    PRIMARY KEY (user_id, category, target)
);

-- Which due-date notices went out, so the hourly job sends each one once.
CREATE TABLE issue_due_notices (
    issue_id uuid NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    due_date date NOT NULL,
    kind     text NOT NULL CHECK (kind IN ('due_soon', 'overdue')),
    PRIMARY KEY (issue_id, due_date, kind)
);

-- Codes that link a Telegram chat to a person: only the hash is stored.
CREATE TABLE telegram_link_codes (
    code_hash  bytea       PRIMARY KEY,
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

-- The single row holding the last update the bot has processed.
CREATE TABLE telegram_state (
    id            integer PRIMARY KEY CHECK (id = 1),
    update_offset bigint  NOT NULL
);

-- A notification email points to no invite and no reset.
ALTER TABLE email_messages DROP CONSTRAINT email_messages_kind_check;
ALTER TABLE email_messages DROP CONSTRAINT email_messages_check;
ALTER TABLE email_messages ADD CONSTRAINT email_messages_kind_check
    CHECK (kind IN ('invite', 'password_reset', 'notification'));
ALTER TABLE email_messages ADD CONSTRAINT email_messages_check
    CHECK ((kind = 'invite' AND invite_id IS NOT NULL AND password_reset_id IS NULL)
        OR (kind = 'password_reset' AND password_reset_id IS NOT NULL AND invite_id IS NULL)
        OR (kind = 'notification' AND invite_id IS NULL AND password_reset_id IS NULL));

-- Subscribe the people who already deal with an issue, soft-deleted issues
-- included so a restore keeps them: the creator, the assignee and everyone who
-- commented. One reason per person, the first of those. This is the same
-- statement as BackfillIssueSubscriptions in db/queries/notifications.sql,
-- for all projects.
INSERT INTO issue_subscriptions (issue_id, user_id, reason, subscribed, created_at, updated_at)
SELECT DISTINCT ON (s.issue_id, s.user_id) s.issue_id, s.user_id, s.reason, true, now(), now()
FROM (
    SELECT i.id AS issue_id, i.creator_id AS user_id, 'creator' AS reason, 1 AS rank
    FROM issues i
    UNION ALL
    SELECT i.id, i.assignee_id, 'assignee', 2
    FROM issues i
    WHERE i.assignee_id IS NOT NULL
    UNION ALL
    SELECT c.issue_id, c.author_id, 'comment', 3
    FROM comments c
    JOIN issues i ON i.id = c.issue_id
) s
ORDER BY s.issue_id, s.user_id, s.rank
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM email_messages WHERE kind = 'notification';
ALTER TABLE email_messages DROP CONSTRAINT email_messages_check;
ALTER TABLE email_messages DROP CONSTRAINT email_messages_kind_check;
ALTER TABLE email_messages ADD CONSTRAINT email_messages_kind_check
    CHECK (kind IN ('invite', 'password_reset'));
ALTER TABLE email_messages ADD CONSTRAINT email_messages_check
    CHECK ((kind = 'invite' AND invite_id IS NOT NULL AND password_reset_id IS NULL)
        OR (kind = 'password_reset' AND password_reset_id IS NOT NULL AND invite_id IS NULL));
DROP TABLE telegram_state;
DROP TABLE telegram_link_codes;
DROP TABLE issue_due_notices;
DROP TABLE notification_prefs;
DROP TABLE notification_channels;
DROP INDEX notifications_undispatched;
DROP TABLE notifications;
DROP TABLE issue_subscriptions;
