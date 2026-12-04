-- +goose Up
-- A verified event over the hourly budget leaves one "limited" row per hour, so
-- the event log shows that events were dropped.
ALTER TABLE git_events DROP CONSTRAINT git_events_status_check;
ALTER TABLE git_events ADD CONSTRAINT git_events_status_check
    CHECK (status IN ('pending', 'processed', 'ignored', 'rejected', 'failed', 'limited'));

-- +goose Down
DELETE FROM git_events WHERE status = 'limited';
ALTER TABLE git_events DROP CONSTRAINT git_events_status_check;
ALTER TABLE git_events ADD CONSTRAINT git_events_status_check
    CHECK (status IN ('pending', 'processed', 'ignored', 'rejected', 'failed'));
