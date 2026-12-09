-- An Imvault album share link in a post becomes a small collage card. The card
-- is a copy of what the link showed, kept only until the link expires and
-- dropped as soon as Imvault stops honouring it.
CREATE TABLE IF NOT EXISTS album_cards (
    post_id INTEGER PRIMARY KEY REFERENCES posts(id) ON DELETE CASCADE,
    url TEXT NOT NULL CHECK(length(url) BETWEEN 1 AND 2048),
    title TEXT NOT NULL CHECK(length(title) BETWEEN 1 AND 200),
    file_count INTEGER NOT NULL CHECK(file_count >= 0),
    expires_at INTEGER NOT NULL CHECK(expires_at > 0),
    checked_at INTEGER NOT NULL CHECK(checked_at > 0)
);
CREATE INDEX IF NOT EXISTS album_cards_expiry ON album_cards(expires_at);
CREATE TABLE IF NOT EXISTS album_card_tiles (
    post_id INTEGER NOT NULL REFERENCES album_cards(post_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK(position BETWEEN 0 AND 3),
    data BLOB NOT NULL CHECK(length(data) BETWEEN 1 AND 524288),
    PRIMARY KEY(post_id, position)
) WITHOUT ROWID;
DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=7));
INSERT INTO schema_version VALUES(7);
