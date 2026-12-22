-- +goose Up
-- likes is what each user liked. target_key is a stable identity, so a like
-- survives a library backend swap: the catalog id for a track, a key made from
-- the names for an album or artist (see internal/likes). The text columns
-- describe the item when it isn't in the library.
--
-- library_id is the matching item in the live library ('' when there is none).
-- It is derived: when the library index moves on, it is worked out again.
-- seq is the row's position in the user's change feed.
CREATE TABLE likes (
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('track', 'album', 'artist')),
  target_key  TEXT NOT NULL,
  title       TEXT NOT NULL,
  artist      TEXT NOT NULL DEFAULT '',
  artist_key  TEXT NOT NULL DEFAULT '',
  album       TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  isrc        TEXT NOT NULL DEFAULT '',
  source      TEXT NOT NULL DEFAULT '',
  external_id TEXT NOT NULL DEFAULT '',
  cover_url   TEXT NOT NULL DEFAULT '',
  library_id  TEXT NOT NULL DEFAULT '',
  liked_at_ms INTEGER NOT NULL,
  seq         INTEGER NOT NULL,
  PRIMARY KEY (user_id, kind, target_key)
);
CREATE INDEX idx_likes_list    ON likes(user_id, kind, liked_at_ms, target_key);
CREATE INDEX idx_likes_library ON likes(user_id, library_id);
CREATE INDEX idx_likes_seq     ON likes(user_id, seq);
CREATE INDEX idx_likes_target  ON likes(target_key);

-- Removed likes, so a syncing client can drop them.
CREATE TABLE like_tombstones (
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,
  target_key TEXT NOT NULL,
  seq        INTEGER NOT NULL,
  deleted_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, kind, target_key)
);
CREATE INDEX idx_like_tombstones_seq ON like_tombstones(user_id, seq);

-- One row per user who has used likes. generation names this feed's history.
-- seq is the last position handed out; tombstones up to pruned_seq may be
-- gone. index_generation and index_seq are the position of the library index
-- the library ids were last worked out from.
CREATE TABLE like_state (
  user_id          TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  generation       TEXT NOT NULL,
  seq              INTEGER NOT NULL DEFAULT 0,
  pruned_seq       INTEGER NOT NULL DEFAULT 0,
  index_generation TEXT NOT NULL DEFAULT '',
  index_seq        INTEGER NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE like_state;
DROP TABLE like_tombstones;
DROP TABLE likes;
