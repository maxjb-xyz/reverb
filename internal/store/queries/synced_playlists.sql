-- name: CreateSyncedPlaylist :execrows
-- Adds a playlist unless its owner already has that one. Zero rows means they do.
INSERT INTO synced_playlists (id, source, external_id, name, cover_url, tracks_json, mode, created_at, last_synced_at, owner_user_id)
SELECT CAST(sqlc.arg(id) AS TEXT), CAST(sqlc.arg(source) AS TEXT), CAST(sqlc.arg(external_id) AS TEXT),
       CAST(sqlc.arg(name) AS TEXT), CAST(sqlc.arg(cover_url) AS TEXT), CAST(sqlc.arg(tracks_json) AS TEXT),
       CAST(sqlc.arg(mode) AS TEXT), CAST(sqlc.arg(created_at) AS INTEGER), CAST(sqlc.arg(created_at) AS INTEGER),
       sqlc.narg(owner_user_id)
WHERE NOT EXISTS (
  SELECT 1 FROM synced_playlists p
  WHERE p.source = sqlc.arg(source) AND p.external_id = sqlc.arg(external_id)
    AND p.owner_user_id IS sqlc.narg(owner_user_id)
);

-- name: FindImportedPlaylist :one
SELECT id FROM synced_playlists
WHERE source = sqlc.arg(source) AND external_id = sqlc.arg(external_id) AND owner_user_id IS sqlc.narg(owner_user_id)
ORDER BY created_at, id LIMIT 1;

-- name: GetSyncedPlaylist :one
SELECT * FROM synced_playlists WHERE id = ?;

-- name: ListSyncedPlaylistsCount :many
-- Returns all playlists for the list view with track_count derived via
-- json_array_length so the Go service never unmarshals the full tracks_json blob.
SELECT id, source, external_id, name, cover_url, mode,
       sync_enabled, sync_interval_sec, auto_download,
       last_synced_at, created_at,
       CAST(json_array_length(tracks_json) AS INTEGER) AS track_count
FROM synced_playlists ORDER BY created_at DESC;

-- name: ListPlaylistsForUser :many
-- What a user sees in their library: their own playlists, those shared with
-- them, and those shared with everyone. member_role is empty for the last kind.
SELECT p.id, p.source, p.external_id, p.name, p.cover_url, p.mode,
       p.sync_enabled, p.sync_interval_sec, p.auto_download, p.last_synced_at,
       CAST(json_array_length(p.tracks_json) AS INTEGER) AS track_count,
       p.owner_user_id, p.shared_everyone,
       COALESCE(o.username, '') AS owner_name,
       COALESCE(m.role, '') AS member_role,
       (SELECT COUNT(*) FROM playlist_members mm WHERE mm.playlist_id = p.id) AS member_count
FROM synced_playlists p
LEFT JOIN users o ON o.id = p.owner_user_id
LEFT JOIN playlist_members m ON m.playlist_id = p.id AND m.user_id = sqlc.arg(user_id)
WHERE p.owner_user_id = sqlc.arg(user_id) OR m.user_id IS NOT NULL OR p.shared_everyone = 1
ORDER BY p.created_at DESC;

-- name: GetPlaylistAccess :one
-- How a playlist relates to one user. Read on every playlist request, so a
-- change of sharing counts from the next one.
SELECT p.owner_user_id, p.shared_everyone, p.mode,
       COALESCE(o.username, '') AS owner_name,
       COALESCE(m.role, '') AS member_role,
       (SELECT COUNT(*) FROM playlist_members mm WHERE mm.playlist_id = p.id) AS member_count
FROM synced_playlists p
LEFT JOIN users o ON o.id = p.owner_user_id
LEFT JOIN playlist_members m ON m.playlist_id = p.id AND m.user_id = sqlc.arg(user_id)
WHERE p.id = sqlc.arg(playlist_id);

-- name: ListPlaylistMembers :many
SELECT m.user_id, u.username, m.role FROM playlist_members m
JOIN users u ON u.id = m.user_id
WHERE m.playlist_id = ? ORDER BY u.username COLLATE NOCASE;

-- name: SetPlaylistSharedEveryone :execrows
UPDATE synced_playlists SET shared_everyone = ? WHERE id = ?;

-- name: ClearPlaylistMembers :exec
DELETE FROM playlist_members WHERE playlist_id = ?;

-- name: AddPlaylistMember :exec
INSERT INTO playlist_members (playlist_id, user_id, role, added_at) VALUES (?, ?, ?, ?);

-- name: RemovePlaylistMember :execrows
DELETE FROM playlist_members WHERE playlist_id = ? AND user_id = ?;

-- name: ListPeople :many
-- The names shown when choosing who to share with.
SELECT id, username FROM users WHERE disabled = 0 AND id <> ? ORDER BY username COLLATE NOCASE;

-- name: ListUsernames :many
SELECT id, username FROM users WHERE id IN (sqlc.slice(ids));

-- name: BackfillSyncedPlaylistOwners :exec
-- Assigns the given owner to every playlist that has no owner yet. Used by the
-- legacy single-admin migration in EnsureSeed (idempotent: only touches NULLs).
UPDATE synced_playlists SET owner_user_id = ? WHERE owner_user_id IS NULL;

-- name: ListDueSyncedPlaylists :many
SELECT * FROM synced_playlists
WHERE sync_enabled = 1 AND sync_interval_sec > 0 AND (last_synced_at + sync_interval_sec) <= ?;

-- name: SavePlaylistTracks :execrows
-- Zero rows means someone else saved first (or the playlist is gone): read it
-- again and redo the change.
UPDATE synced_playlists SET tracks_json = ?, last_synced_at = ?, revision = revision + 1
WHERE id = ? AND revision = ?;

-- name: SavePlaylistFromSource :execrows
-- SavePlaylistTracks plus the name and cover the source has now.
UPDATE synced_playlists SET name = ?, cover_url = ?, tracks_json = ?, last_synced_at = ?, revision = revision + 1
WHERE id = ? AND revision = ?;

-- name: RenamePlaylist :execrows
UPDATE synced_playlists SET name = ? WHERE id = ?;

-- name: SetPlaylistCover :execrows
UPDATE synced_playlists SET cover_url = ? WHERE id = ?;

-- name: UpdateSyncedPlaylistSettings :exec
UPDATE synced_playlists SET sync_enabled = ?, sync_interval_sec = ?, auto_download = ? WHERE id = ?;

-- name: DeleteSyncedPlaylist :exec
DELETE FROM synced_playlists WHERE id = ?;
