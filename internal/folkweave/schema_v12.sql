-- Requests to join. A row is a pending account exactly when join_nonce is
-- set: it holds its username and can do nothing until an owner approves it.
-- Approval clears the nonce and keeps the request time, message and source,
-- with who approved it and when, as the record of how the member joined.
ALTER TABLE users ADD COLUMN join_nonce TEXT
  CHECK (join_nonce IS NULL OR (length(join_nonce) = 32 AND join_nonce NOT GLOB '*[^0-9a-f]*'));
ALTER TABLE users ADD COLUMN join_requested_at INTEGER;
ALTER TABLE users ADD COLUMN join_message TEXT NOT NULL DEFAULT '' CHECK (length(join_message) <= 500);
ALTER TABLE users ADD COLUMN join_via TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN join_approved_at INTEGER;
ALTER TABLE users ADD COLUMN join_approved_by INTEGER REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS users_join_pending ON users(join_requested_at) WHERE join_nonce IS NOT NULL;
-- The owner's choice to take requests, off until an owner turns it on, and
-- the two limits on them.
ALTER TABLE settings ADD COLUMN ask_to_join INTEGER NOT NULL DEFAULT 0 CHECK (ask_to_join IN (0,1));
ALTER TABLE settings ADD COLUMN join_waiting_limit INTEGER NOT NULL DEFAULT 50 CHECK (join_waiting_limit BETWEEN 1 AND 1000);
ALTER TABLE settings ADD COLUMN join_hourly_limit INTEGER NOT NULL DEFAULT 5 CHECK (join_hourly_limit BETWEEN 1 AND 60);
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=12));
INSERT INTO schema_version VALUES(12);
