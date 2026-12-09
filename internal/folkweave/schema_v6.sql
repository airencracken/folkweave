CREATE TABLE IF NOT EXISTS post_events (
    post_id INTEGER PRIMARY KEY REFERENCES posts(id) ON DELETE CASCADE,
    uid TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL CHECK(length(title) BETWEEN 1 AND 100),
    place TEXT NOT NULL CHECK(length(place)<=240),
    starts INTEGER NOT NULL CHECK(starts>0),
    ends INTEGER NOT NULL CHECK(ends>starts AND ends-starts<=604800)
);
CREATE TABLE IF NOT EXISTS event_rsvps (
    post_id INTEGER NOT NULL REFERENCES post_events(post_id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    response TEXT NOT NULL CHECK(response IN ('going','maybe','declined')),
    PRIMARY KEY(post_id,user_id)
) WITHOUT ROWID;
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=6));
INSERT INTO schema_version VALUES(6);
