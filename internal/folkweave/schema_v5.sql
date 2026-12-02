CREATE TABLE pinned_posts (
  post_id INTEGER PRIMARY KEY REFERENCES posts(id) ON DELETE CASCADE,
  pinned_at INTEGER NOT NULL
);
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=5));
INSERT INTO schema_version VALUES(5);
