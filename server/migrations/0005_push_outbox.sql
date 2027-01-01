-- Events still to be pushed. A row is written in the same transaction as its
-- event and deleted once delivery is finished, so a restart loses nothing.
CREATE TABLE push_outbox (
    event_id        TEXT PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
    -- 0 until silence rules have been checked; the worker ignores such rows.
    ready           INTEGER NOT NULL DEFAULT 0,
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT NOT NULL,
    created_at      TEXT NOT NULL
);
CREATE INDEX push_outbox_due ON push_outbox(ready, next_attempt_at);
