-- name: UpsertLike :exec
-- Liking a song again keeps when it was first liked.
INSERT INTO liked_tracks (user_id, catalog_id, library_track_id, track, liked_at)
VALUES (?,?,?,?,?)
ON CONFLICT (user_id, catalog_id) DO UPDATE SET
  library_track_id = excluded.library_track_id, track = excluded.track;

-- name: DeleteLike :execrows
-- id is a library song id or a catalog id.
DELETE FROM liked_tracks
WHERE user_id = sqlc.arg(user_id) AND (library_track_id = sqlc.arg(id) OR catalog_id = sqlc.arg(id));

-- name: UpdateLikeLibraryID :exec
UPDATE liked_tracks SET library_track_id = ? WHERE user_id = ? AND catalog_id = ?;

-- name: ListLikes :many
SELECT l.catalog_id, l.library_track_id, l.track, l.liked_at,
       CAST(t.library_track_id IS NOT NULL AS INTEGER) AS in_index,
       COALESCE(t.title, '') AS title, COALESCE(t.artist, '') AS artist, COALESCE(t.artist_id, '') AS artist_id,
       COALESCE(t.album, '') AS album, COALESCE(t.album_id, '') AS album_id,
       COALESCE(t.cover_art_id, '') AS cover_art_id, COALESCE(t.track_number, 0) AS track_number,
       COALESCE(t.disc_number, 0) AS disc_number, COALESCE(t.duration_ms, 0) AS duration_ms,
       COALESCE(t.bit_rate, 0) AS bit_rate, COALESCE(t.suffix, '') AS suffix,
       COALESCE(t.content_type, '') AS content_type, COALESCE(t.isrc, '') AS isrc
FROM liked_tracks l LEFT JOIN library_tracks t ON t.library_track_id = l.library_track_id
WHERE l.user_id = ?
ORDER BY l.liked_at DESC, l.rowid DESC;

-- name: ListLikesForTaste :many
SELECT l.catalog_id, l.library_track_id, l.liked_at, e.title, e.artist
FROM liked_tracks l JOIN catalog_entity e ON e.id = l.catalog_id
WHERE l.user_id = ?
ORDER BY l.liked_at;

-- name: RepointLikes :exec
-- OR IGNORE: if the user already likes the winner, the loser row stays behind
-- and DeleteLikesForCatalog removes it.
UPDATE OR IGNORE liked_tracks SET catalog_id = ? WHERE catalog_id = ?;

-- name: DeleteLikesForCatalog :exec
DELETE FROM liked_tracks WHERE catalog_id = ?;
