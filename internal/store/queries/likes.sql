-- name: EnsureLikeState :exec
-- Also takes the write lock when it is the first statement of a transaction.
INSERT INTO like_state (user_id, generation) VALUES (?, ?) ON CONFLICT (user_id) DO NOTHING;

-- name: GetLikeState :one
SELECT * FROM like_state WHERE user_id = ?;

-- name: ListLikeUsers :many
SELECT user_id FROM like_state;

-- name: NextLikeSeq :one
UPDATE like_state SET seq = seq + 1 WHERE user_id = ? RETURNING seq;

-- name: SetLikeIndexPosition :exec
UPDATE like_state SET index_generation = ?, index_seq = ? WHERE user_id = ?;

-- name: SetLikePrunedSeq :exec
UPDATE like_state SET pruned_seq = ? WHERE user_id = ?;

-- name: InsertLike :exec
INSERT INTO likes (user_id, kind, target_key, title, artist, artist_key, album, duration_ms, isrc, source, external_id, cover_url, library_id, liked_at_ms, seq)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?);

-- name: GetLike :one
SELECT * FROM likes WHERE user_id = ? AND kind = ? AND target_key = ?;

-- name: SetLikeLibraryID :execrows
UPDATE likes SET library_id = sqlc.arg('library_id'), seq = sqlc.arg('seq')
WHERE user_id = sqlc.arg('user_id') AND kind = sqlc.arg('kind') AND target_key = sqlc.arg('target_key')
  AND library_id = sqlc.arg('was');

-- name: DeleteLike :exec
DELETE FROM likes WHERE user_id = ? AND kind = ? AND target_key = ?;

-- name: ListLikes :many
-- One page, newest first, going on after (before_ms, before_key).
SELECT * FROM likes
WHERE user_id = sqlc.arg('user_id') AND kind = sqlc.arg('kind')
  AND (liked_at_ms, target_key) < (CAST(sqlc.arg('before_ms') AS INTEGER), CAST(sqlc.arg('before_key') AS TEXT))
ORDER BY liked_at_ms DESC, target_key DESC
LIMIT sqlc.arg('max');

-- name: CountLikes :one
SELECT COUNT(*) FROM likes WHERE user_id = ? AND kind = ?;

-- name: ListAllLikes :many
SELECT * FROM likes WHERE user_id = ?;

-- name: ListLikesByLibraryIDs :many
SELECT * FROM likes WHERE user_id = sqlc.arg('user_id') AND library_id IN (sqlc.slice('ids'));

-- name: ListLikesByKeys :many
SELECT * FROM likes WHERE user_id = sqlc.arg('user_id') AND target_key IN (sqlc.slice('keys'));

-- name: ListChangedLikes :many
SELECT * FROM likes WHERE user_id = ? AND seq > ? ORDER BY seq LIMIT ?;

-- name: UpsertLikeTombstone :exec
INSERT INTO like_tombstones (user_id, kind, target_key, seq, deleted_at) VALUES (?,?,?,?,?)
ON CONFLICT (user_id, kind, target_key) DO UPDATE SET seq = excluded.seq, deleted_at = excluded.deleted_at;

-- name: DeleteLikeTombstone :exec
DELETE FROM like_tombstones WHERE user_id = ? AND kind = ? AND target_key = ?;

-- name: ListLikeTombstones :many
SELECT * FROM like_tombstones WHERE user_id = ? AND seq > ? ORDER BY seq LIMIT ?;

-- name: MaxLikeTombstoneSeqBefore :one
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) FROM like_tombstones WHERE user_id = ? AND deleted_at < ?;

-- name: DeleteLikeTombstonesThrough :exec
DELETE FROM like_tombstones WHERE user_id = ? AND seq <= ?;

-- name: ListAliasCatalogIDs :many
SELECT alias_value, catalog_id FROM catalog_alias
WHERE alias_kind = sqlc.arg('kind') AND alias_value IN (sqlc.slice('vals'));

-- name: BumpLikeSeqForTrack :exec
-- The next four move track likes to the surviving id when the catalog merges
-- two entries. In the feed the old key is removed and the new one added.
UPDATE like_state SET seq = seq + 2
WHERE user_id IN (SELECT l.user_id FROM likes l WHERE l.kind = 'track' AND l.target_key = ?);

-- name: TombstoneTrackLikes :exec
INSERT OR REPLACE INTO like_tombstones (user_id, kind, target_key, seq, deleted_at)
SELECT l.user_id, l.kind, l.target_key, s.seq - 1, CAST(sqlc.arg('now') AS INTEGER)
FROM likes l JOIN like_state s ON s.user_id = l.user_id
WHERE l.kind = 'track' AND l.target_key = sqlc.arg('loser');

-- name: RepointTrackLikes :exec
-- OR IGNORE: if the user liked both, the loser row stays behind and
-- DeleteTrackLikesFor removes it.
UPDATE OR IGNORE likes SET target_key = sqlc.arg('winner'),
  seq = (SELECT s.seq FROM like_state s WHERE s.user_id = likes.user_id)
WHERE likes.kind = 'track' AND likes.target_key = sqlc.arg('loser');

-- name: DeleteTrackLikesFor :exec
DELETE FROM likes WHERE kind = 'track' AND target_key = ?;

-- name: DeleteTrackTombstonesOfLiked :exec
DELETE FROM like_tombstones WHERE like_tombstones.kind = 'track' AND like_tombstones.target_key = sqlc.arg('target_key')
  AND EXISTS (SELECT 1 FROM likes l WHERE l.user_id = like_tombstones.user_id AND l.kind = 'track' AND l.target_key = sqlc.arg('target_key'));

-- name: DeleteFeedbackOfLiked :exec
-- A like and a thumbs-down exclude each other. When a merge brings both
-- together, the like stays.
DELETE FROM taste_feedback WHERE taste_feedback.target_kind = 'track' AND taste_feedback.target_key = sqlc.arg('target_key')
  AND EXISTS (SELECT 1 FROM likes l WHERE l.user_id = taste_feedback.user_id AND l.kind = 'track' AND l.target_key = sqlc.arg('target_key'));

-- name: ListLibraryAlbumsByIDs :many
SELECT * FROM library_albums WHERE album_id IN (sqlc.slice('ids'));

-- name: ListLibraryArtistsByIDs :many
SELECT * FROM library_artists WHERE artist_id IN (sqlc.slice('ids'));

-- name: ListLibraryTracksBySearchKeys :many
SELECT * FROM library_tracks WHERE search_key IN (sqlc.slice('keys'));
