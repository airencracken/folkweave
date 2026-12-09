-- A poll in a post. Votes are not anonymous: results name who chose what.
-- Removing the post removes its poll, choices and votes.
CREATE TABLE IF NOT EXISTS post_polls (
    post_id INTEGER PRIMARY KEY REFERENCES posts(id) ON DELETE CASCADE,
    question TEXT NOT NULL CHECK(length(question) BETWEEN 1 AND 160),
    multiple INTEGER NOT NULL CHECK(multiple IN (0,1)),
    closes_at INTEGER CHECK(closes_at IS NULL OR closes_at > 0),
    closed INTEGER NOT NULL DEFAULT 0 CHECK(closed IN (0,1))
);
CREATE TABLE IF NOT EXISTS poll_choices (
    post_id INTEGER NOT NULL REFERENCES post_polls(post_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK(position BETWEEN 1 AND 10),
    label TEXT NOT NULL CHECK(length(label) BETWEEN 1 AND 120),
    PRIMARY KEY(post_id, position)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS poll_votes (
    post_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    PRIMARY KEY(post_id, user_id, position),
    FOREIGN KEY(post_id, position) REFERENCES poll_choices(post_id, position) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS poll_votes_user ON poll_votes(user_id);
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=9));
INSERT INTO schema_version VALUES(9);
