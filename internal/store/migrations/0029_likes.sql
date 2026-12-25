-- +goose Up
-- liked_tracks is each user's Liked Songs. A like belongs to the song's catalog
-- entity, so it survives a library swap or rescan that changes library ids;
-- library_track_id is where the song was last found and track is the metadata
-- it was liked with, shown when the library index doesn't have the song.
CREATE TABLE liked_tracks (
  user_id          TEXT NOT NULL,
  catalog_id       TEXT NOT NULL REFERENCES catalog_entity(id),
  library_track_id TEXT NOT NULL,
  track            TEXT NOT NULL DEFAULT '{}', -- core.Track as JSON
  liked_at         INTEGER NOT NULL,
  PRIMARY KEY (user_id, catalog_id)
);
CREATE INDEX idx_liked_tracks_user_time ON liked_tracks(user_id, liked_at);
CREATE INDEX idx_liked_tracks_user_lib  ON liked_tracks(user_id, library_track_id);

-- track_loudness holds how many decibels to turn each song up or down so songs
-- play at the same loudness: from the file's ReplayGain tags, or measured.
-- Failed measurements keep their error and are retried after a while.
CREATE TABLE track_loudness (
  library_track_id TEXT PRIMARY KEY,
  gain_db          REAL NOT NULL DEFAULT 0,
  source           TEXT NOT NULL DEFAULT '', -- tag | measured
  error            TEXT NOT NULL DEFAULT '',
  measured_at      INTEGER NOT NULL
);

-- The Songs page lists the whole index by title.
CREATE INDEX idx_library_tracks_title ON library_tracks(title COLLATE NOCASE);

-- +goose Down
DROP INDEX idx_library_tracks_title;
DROP TABLE track_loudness;
DROP TABLE liked_tracks;
