-- +goose Up
-- The library index grows two uses beyond recommendations: fast local search
-- and a change feed clients sync from.
--
-- changed_seq is the position of a row's last real change in the feed; an
-- unchanged row keeps it across rebuilds. epoch is now only the rebuild that
-- last wrote the row. doc_id is the row's rowid in library_tracks_fts, and
-- search_key its folded title. 0 means "written before this migration"; the
-- next rebuild fills those rows in.
ALTER TABLE library_tracks ADD COLUMN album_artist    TEXT NOT NULL DEFAULT '';
ALTER TABLE library_tracks ADD COLUMN album_artist_id TEXT NOT NULL DEFAULT '';
ALTER TABLE library_tracks ADD COLUMN track_gain      REAL;
ALTER TABLE library_tracks ADD COLUMN track_peak      REAL;
ALTER TABLE library_tracks ADD COLUMN album_gain      REAL;
ALTER TABLE library_tracks ADD COLUMN album_peak      REAL;
ALTER TABLE library_tracks ADD COLUMN search_key      TEXT NOT NULL DEFAULT '';
ALTER TABLE library_tracks ADD COLUMN doc_id          INTEGER NOT NULL DEFAULT 0;
ALTER TABLE library_tracks ADD COLUMN changed_seq     INTEGER NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX idx_library_tracks_doc ON library_tracks(doc_id) WHERE doc_id > 0;
CREATE INDEX idx_library_tracks_changed ON library_tracks(changed_seq);
CREATE INDEX idx_library_tracks_search  ON library_tracks(search_key);

-- Albums and artists as the library adapter would return them from a search,
-- derived from the tracks of the last complete walk.
CREATE TABLE library_albums (
  doc_id       INTEGER PRIMARY KEY,
  album_id     TEXT NOT NULL UNIQUE,
  name         TEXT NOT NULL,
  artist       TEXT NOT NULL DEFAULT '',
  artist_id    TEXT NOT NULL DEFAULT '',
  cover_art_id TEXT NOT NULL DEFAULT '',
  year         INTEGER NOT NULL DEFAULT 0,
  song_count   INTEGER NOT NULL DEFAULT 0,
  duration_ms  INTEGER NOT NULL DEFAULT 0,
  search_key   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_library_albums_search ON library_albums(search_key);

CREATE TABLE library_artists (
  doc_id       INTEGER PRIMARY KEY,
  artist_id    TEXT NOT NULL UNIQUE,
  name         TEXT NOT NULL,
  cover_art_id TEXT NOT NULL DEFAULT '',
  album_count  INTEGER NOT NULL DEFAULT 0,
  search_key   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_library_artists_search ON library_artists(search_key);

-- Full-text indexes. Text is folded (case, diacritics, punctuation) before it
-- goes in, so the plain ascii tokenizer only has to split on spaces. They are
-- contentless: rowid is the doc_id of the row above.
CREATE VIRTUAL TABLE library_tracks_fts USING fts5(title, artist, album, tokenize='ascii', prefix='1 2 3', content='', contentless_delete=1);
CREATE VIRTUAL TABLE library_albums_fts USING fts5(name, artist, tokenize='ascii', prefix='1 2 3', content='', contentless_delete=1);
CREATE VIRTUAL TABLE library_artists_fts USING fts5(name, tokenize='ascii', prefix='1 2 3', content='', contentless_delete=1);
-- Every word in the track index, for correcting typos.
CREATE VIRTUAL TABLE library_words USING fts5vocab('library_tracks_fts', 'row');

-- Tracks that left the library, so a syncing client can drop them.
CREATE TABLE library_tombstones (
  library_track_id TEXT PRIMARY KEY,
  seq              INTEGER NOT NULL,
  deleted_at       INTEGER NOT NULL
);
CREATE INDEX idx_library_tombstones_seq ON library_tombstones(seq);

-- One row. generation names this index's history: it changes when the library
-- backend does, because track ids then mean something else. seq is the last
-- feed position handed out. Tombstones up to pruned_seq may be gone. complete
-- is 1 once a full walk has finished. doc_version is the search-text format
-- the rows were written with.
CREATE TABLE library_index_state (
  id          INTEGER PRIMARY KEY CHECK (id = 1),
  backend     TEXT NOT NULL DEFAULT '',
  generation  TEXT NOT NULL DEFAULT '',
  seq         INTEGER NOT NULL DEFAULT 0,
  pruned_seq  INTEGER NOT NULL DEFAULT 0,
  complete    INTEGER NOT NULL DEFAULT 0,
  doc_version INTEGER NOT NULL DEFAULT 0
);
INSERT INTO library_index_state (id) VALUES (1);

-- +goose Down
DROP TABLE library_index_state;
DROP TABLE library_tombstones;
DROP TABLE library_words;
DROP TABLE library_artists_fts;
DROP TABLE library_albums_fts;
DROP TABLE library_tracks_fts;
DROP TABLE library_artists;
DROP TABLE library_albums;
DROP INDEX idx_library_tracks_search;
DROP INDEX idx_library_tracks_changed;
DROP INDEX idx_library_tracks_doc;
ALTER TABLE library_tracks DROP COLUMN changed_seq;
ALTER TABLE library_tracks DROP COLUMN doc_id;
ALTER TABLE library_tracks DROP COLUMN search_key;
ALTER TABLE library_tracks DROP COLUMN album_peak;
ALTER TABLE library_tracks DROP COLUMN album_gain;
ALTER TABLE library_tracks DROP COLUMN track_peak;
ALTER TABLE library_tracks DROP COLUMN track_gain;
ALTER TABLE library_tracks DROP COLUMN album_artist_id;
ALTER TABLE library_tracks DROP COLUMN album_artist;
