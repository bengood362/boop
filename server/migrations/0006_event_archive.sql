-- Set when the owner dismisses the event; NULL while it is in the inbox.
ALTER TABLE events ADD COLUMN archived_at TEXT;
CREATE INDEX events_inbox ON events(created_at, id) WHERE archived_at IS NULL;
