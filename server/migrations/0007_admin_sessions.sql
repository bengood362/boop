-- Web UI logins, so a restart does not sign everyone out.
CREATE TABLE admin_sessions (
    token_hash TEXT PRIMARY KEY,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX admin_sessions_expires_at ON admin_sessions(expires_at);

-- Salted PBKDF2 hash of the admin username and password the sessions belong to.
-- When the configured ones stop matching it, every session is deleted.
CREATE TABLE admin_credentials (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    salt       BLOB NOT NULL,
    hash       BLOB NOT NULL,
    updated_at TEXT NOT NULL
);
