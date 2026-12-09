-- Video clips, kept as uploaded apart from overwritten metadata, in chunks
-- so a range request reads only what it needs. Removing the post removes
-- them; backups copy them with the rest of the database.
CREATE TABLE IF NOT EXISTS clips (
    id TEXT PRIMARY KEY CHECK(length(id) = 32),
    post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK(position BETWEEN 0 AND 2),
    kind TEXT NOT NULL CHECK(kind IN ('webm','mp4')),
    alt TEXT NOT NULL CHECK(length(alt) <= 1000),
    size INTEGER NOT NULL CHECK(size BETWEEN 1 AND 20971520),
    width INTEGER NOT NULL DEFAULT 0 CHECK(width BETWEEN 0 AND 16384),
    height INTEGER NOT NULL DEFAULT 0 CHECK(height BETWEEN 0 AND 16384),
    poster BLOB CHECK(poster IS NULL OR length(poster) BETWEEN 1 AND 524288),
    UNIQUE(post_id, position)
);
CREATE TABLE IF NOT EXISTS clip_chunks (
    clip_id TEXT NOT NULL REFERENCES clips(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK(seq BETWEEN 0 AND 79),
    data BLOB NOT NULL CHECK(length(data) BETWEEN 1 AND 262144),
    UNIQUE(clip_id, seq)
);
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=10));
INSERT INTO schema_version VALUES(10);
