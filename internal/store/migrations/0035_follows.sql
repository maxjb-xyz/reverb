-- +goose Up
-- followed_artists: one row per artist somebody follows, shared by everyone
-- who follows them. It is not tied to one library or source: artist_key is the
-- normalized name, and followed_artist_sources says who the artist is on each
-- source, so two artists with one name stay apart.
CREATE TABLE followed_artists (
  id         TEXT PRIMARY KEY,
  artist_key TEXT NOT NULL,
  name       TEXT NOT NULL,
  cover_url  TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE INDEX idx_followed_artists_key ON followed_artists(artist_key);

-- external_id '' records "looked up, no confident match". checked_at is when
-- the last successful check began; 0 means the source was never checked, so
-- the next check only records what is already out.
CREATE TABLE followed_artist_sources (
  artist_id     TEXT NOT NULL REFERENCES followed_artists(id) ON DELETE CASCADE,
  source        TEXT NOT NULL,
  external_id   TEXT NOT NULL DEFAULT '',
  checked_at    INTEGER NOT NULL DEFAULT 0,
  next_check_at INTEGER NOT NULL DEFAULT 0,
  failures      INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (artist_id, source)
);
CREATE UNIQUE INDEX idx_followed_artist_sources_external
  ON followed_artist_sources(source, external_id) WHERE external_id != '';

CREATE TABLE artist_follows (
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  artist_id  TEXT NOT NULL REFERENCES followed_artists(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, artist_id)
);
CREATE INDEX idx_artist_follows_artist ON artist_follows(artist_id);

-- artist_releases: every release seen for a followed artist, per source.
-- title_key is the title without its edition. state is seen, upcoming (its
-- date is in the future) or undated (its date is unknown or only a year).
CREATE TABLE artist_releases (
  artist_id     TEXT NOT NULL REFERENCES followed_artists(id) ON DELETE CASCADE,
  source        TEXT NOT NULL,
  kind          TEXT NOT NULL,             -- album | single
  title_key     TEXT NOT NULL,
  external_id   TEXT NOT NULL,
  name          TEXT NOT NULL,
  cover_url     TEXT NOT NULL DEFAULT '',
  release_date  TEXT NOT NULL DEFAULT '',  -- YYYY-MM-DD, YYYY-MM, YYYY or ''
  total_tracks  INTEGER NOT NULL DEFAULT 0,
  state         TEXT NOT NULL DEFAULT 'seen',
  first_seen_at INTEGER NOT NULL,
  PRIMARY KEY (artist_id, source, kind, title_key)
);
CREATE INDEX idx_artist_releases_date ON artist_releases(release_date);

-- release_alerts: who is told about which release, at most once each.
-- notified_at 0 means it is still waiting to go out.
CREATE TABLE release_alerts (
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  artist_id   TEXT NOT NULL REFERENCES followed_artists(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL,
  title_key   TEXT NOT NULL,
  source      TEXT NOT NULL,
  created_at  INTEGER NOT NULL,
  notified_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, artist_id, kind, title_key)
);
CREATE INDEX idx_release_alerts_waiting ON release_alerts(notified_at);

CREATE TABLE follow_prefs (
  user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  notify     INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL
);

-- What a notification is about, as JSON, for types that need more than
-- request_id. Empty for the rest.
ALTER TABLE notifications ADD COLUMN data_json TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE notifications DROP COLUMN data_json;
DROP TABLE follow_prefs;
DROP TABLE release_alerts;
DROP TABLE artist_releases;
DROP TABLE artist_follows;
DROP TABLE followed_artist_sources;
DROP TABLE followed_artists;
