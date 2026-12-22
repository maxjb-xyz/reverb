-- +goose Up
-- What browsing the whole library needs: names in sorting form, when an album
-- was added, and which genres its songs carry. Reverb fills these in with the
-- next index rebuild; until then browsing asks the library server.
ALTER TABLE library_tracks ADD COLUMN sort_key    TEXT NOT NULL DEFAULT '';
ALTER TABLE library_tracks ADD COLUMN artist_sort TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_library_tracks_sort        ON library_tracks(sort_key);
CREATE INDEX idx_library_tracks_artist_sort ON library_tracks(artist_sort);

ALTER TABLE library_albums ADD COLUMN sort_key    TEXT NOT NULL DEFAULT '';
ALTER TABLE library_albums ADD COLUMN artist_sort TEXT NOT NULL DEFAULT '';
ALTER TABLE library_albums ADD COLUMN added_at    INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_library_albums_artist ON library_albums(artist_id);

-- listed is 0 for an artist the library server leaves out of its own artist
-- list, such as one who only appears as a guest. Search finds them; browsing
-- leaves them out too.
ALTER TABLE library_artists ADD COLUMN sort_key TEXT NOT NULL DEFAULT '';
ALTER TABLE library_artists ADD COLUMN listed   INTEGER NOT NULL DEFAULT 1;

CREATE TABLE library_genres (
  genre_key    TEXT PRIMARY KEY,
  label        TEXT NOT NULL,
  tracks       INTEGER NOT NULL,
  albums       INTEGER NOT NULL,
  cover_art_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE library_album_genres (
  genre_key TEXT NOT NULL,
  album_id  TEXT NOT NULL,
  tracks    INTEGER NOT NULL,
  PRIMARY KEY (genre_key, album_id)
) WITHOUT ROWID;

-- Mood lookups must not read past the embeddings, which are large.
CREATE INDEX idx_track_features_mood ON track_features(energy, tempo, library_track_id) WHERE error = '';

-- +goose Down
DROP INDEX idx_track_features_mood;
DROP TABLE library_album_genres;
DROP TABLE library_genres;
ALTER TABLE library_artists DROP COLUMN listed;
ALTER TABLE library_artists DROP COLUMN sort_key;
DROP INDEX idx_library_albums_artist;
ALTER TABLE library_albums DROP COLUMN added_at;
ALTER TABLE library_albums DROP COLUMN artist_sort;
ALTER TABLE library_albums DROP COLUMN sort_key;
DROP INDEX idx_library_tracks_artist_sort;
DROP INDEX idx_library_tracks_sort;
ALTER TABLE library_tracks DROP COLUMN artist_sort;
ALTER TABLE library_tracks DROP COLUMN sort_key;
