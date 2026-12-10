-- API keys. Only a digest of each key is kept; the 12-character prefix finds
-- the row. Keys go with their member, and are removed when an owner resets
-- the member's password or suspends them.
CREATE TABLE IF NOT EXISTS api_keys (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 80),
    prefix TEXT NOT NULL UNIQUE CHECK(length(prefix) = 12),
    hash TEXT NOT NULL CHECK(length(hash) = 64),
    scopes TEXT NOT NULL CHECK(length(scopes) BETWEEN 1 AND 200),
    created_at INTEGER NOT NULL,
    last_used_at INTEGER
);
CREATE INDEX IF NOT EXISTS api_keys_user ON api_keys(user_id);
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=11));
INSERT INTO schema_version VALUES(11);
