-- Indexes for reading pages at scale. photos_listing covers the photo list a
-- timeline draws, so SQLite never reads the photo bytes' pages to draw a
-- page or search descriptions. posts_created serves On this day.
CREATE INDEX IF NOT EXISTS photos_listing ON photos(post_id, position, id, alt, width, height);
CREATE INDEX IF NOT EXISTS posts_created ON posts(created_at);
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=8));
INSERT INTO schema_version VALUES(8);
