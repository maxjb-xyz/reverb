-- +goose Up
-- Every existing playlist stays private: shared with nobody.
ALTER TABLE synced_playlists ADD COLUMN shared_everyone INTEGER NOT NULL DEFAULT 0;
-- Goes up with every change to tracks_json. A writer names the revision it
-- read, so two people editing at once can't undo each other's change.
ALTER TABLE synced_playlists ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;

CREATE TABLE playlist_members (
  playlist_id TEXT NOT NULL REFERENCES synced_playlists(id) ON DELETE CASCADE,
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role        TEXT NOT NULL CHECK (role IN ('viewer', 'collaborator')),
  added_at    INTEGER NOT NULL,
  PRIMARY KEY (playlist_id, user_id)
);
CREATE INDEX idx_playlist_members_user ON playlist_members(user_id);

-- One import per person instead of one per server. Importing a playlist someone
-- else already had used to take theirs over. It is not unique: a deleted user's
-- playlists move to the server owner, who may have the same one.
DROP INDEX idx_synced_playlists_source_external;
CREATE INDEX idx_synced_playlists_source_external ON synced_playlists(source, external_id, owner_user_id);

-- +goose Down
DROP INDEX idx_synced_playlists_source_external;
-- The old index allows one row per external playlist. Keep the oldest as it is
-- and rename the rest, so no playlist is lost; they just stop syncing.
UPDATE synced_playlists SET external_id = external_id || '#' || id, sync_enabled = 0
WHERE EXISTS (
  SELECT 1 FROM synced_playlists AS older
  WHERE older.source = synced_playlists.source
    AND older.external_id = synced_playlists.external_id
    AND older.rowid < synced_playlists.rowid
);
CREATE UNIQUE INDEX idx_synced_playlists_source_external ON synced_playlists(source, external_id);
DROP TABLE playlist_members;
ALTER TABLE synced_playlists DROP COLUMN revision;
ALTER TABLE synced_playlists DROP COLUMN shared_everyone;
