-- name: InsertFollowedArtist :exec
INSERT INTO followed_artists (id, artist_key, name, cover_url, created_at) VALUES (?,?,?,?,?);

-- name: GetFollowedArtist :one
SELECT * FROM followed_artists WHERE id = ?;

-- name: ListFollowedArtistsByKey :many
SELECT * FROM followed_artists WHERE artist_key = ? ORDER BY created_at, id;

-- name: GetFollowedArtistByExternal :one
SELECT a.* FROM followed_artists a
JOIN followed_artist_sources s ON s.artist_id = a.id
WHERE s.source = ? AND s.external_id = ?;

-- name: SetFollowedArtistCover :exec
UPDATE followed_artists SET cover_url = ? WHERE id = ?;

-- name: DeleteUnfollowedArtists :exec
-- Artists nobody follows any more, checked long enough ago that following
-- them again starts over anyway.
DELETE FROM followed_artists
WHERE followed_artists.created_at < sqlc.arg('before')
  AND NOT EXISTS (SELECT 1 FROM artist_follows f WHERE f.artist_id = followed_artists.id)
  AND NOT EXISTS (SELECT 1 FROM followed_artist_sources s WHERE s.artist_id = followed_artists.id AND s.checked_at >= sqlc.arg('before'));

-- name: InsertArtistFollow :exec
INSERT OR IGNORE INTO artist_follows (user_id, artist_id, created_at) VALUES (?,?,?);

-- name: DeleteArtistFollow :exec
DELETE FROM artist_follows WHERE user_id = ? AND artist_id = ?;

-- name: GetArtistFollow :one
SELECT * FROM artist_follows WHERE user_id = ? AND artist_id = ?;

-- name: CountArtistFollows :one
SELECT COUNT(*) FROM artist_follows f JOIN followed_artists a ON a.id = f.artist_id
WHERE f.user_id = sqlc.arg('user_id') AND instr(a.artist_key, CAST(sqlc.arg('q') AS TEXT)) > 0;

-- name: ListArtistFollows :many
-- instr(x, '') is 1, so an empty q lists everyone.
SELECT a.*, f.created_at AS followed_at
FROM artist_follows f JOIN followed_artists a ON a.id = f.artist_id
WHERE f.user_id = sqlc.arg('user_id') AND instr(a.artist_key, CAST(sqlc.arg('q') AS TEXT)) > 0
ORDER BY a.artist_key, a.id
LIMIT sqlc.arg('max') OFFSET sqlc.arg('skip');

-- name: ListReleaseFollowers :many
-- Who can be told about an artist's releases: followers with alerts on.
SELECT f.user_id, f.created_at
FROM artist_follows f
JOIN users u ON u.id = f.user_id AND u.disabled = 0
LEFT JOIN follow_prefs p ON p.user_id = f.user_id
WHERE f.artist_id = ? AND COALESCE(p.notify, 1) = 1;

-- name: GetFollowedArtistSource :one
SELECT * FROM followed_artist_sources WHERE artist_id = ? AND source = ?;

-- name: ListFollowedArtistSources :many
SELECT * FROM followed_artist_sources WHERE artist_id IN (sqlc.slice('ids')) ORDER BY source;

-- name: UpsertFollowedArtistSource :execrows
-- Changes nothing if somebody's follow linked the artist to another id since
-- the row was read: a check can take minutes.
INSERT INTO followed_artist_sources (artist_id, source, external_id, checked_at, next_check_at, failures)
VALUES (?,?,?,?,?,?)
ON CONFLICT (artist_id, source) DO UPDATE SET
  external_id = excluded.external_id, checked_at = excluded.checked_at,
  next_check_at = excluded.next_check_at, failures = excluded.failures
WHERE followed_artist_sources.external_id IN ('', excluded.external_id);

-- name: ListArtistsDueForReleases :many
-- Followed artists a source should be asked about now, longest waiting first.
-- One row per artist, however many people follow them.
SELECT a.*
FROM followed_artists a
LEFT JOIN followed_artist_sources s ON s.artist_id = a.id AND s.source = sqlc.arg('source')
WHERE COALESCE(s.next_check_at, 0) <= sqlc.arg('now')
  AND EXISTS (SELECT 1 FROM artist_follows f JOIN users u ON u.id = f.user_id AND u.disabled = 0 WHERE f.artist_id = a.id)
ORDER BY COALESCE(s.next_check_at, 0), a.created_at, a.id
LIMIT sqlc.arg('max');

-- name: ListArtistReleases :many
SELECT * FROM artist_releases WHERE artist_id = ?;

-- name: UpsertArtistRelease :exec
INSERT INTO artist_releases (artist_id, source, kind, title_key, external_id, name, cover_url, release_date, total_tracks, state, first_seen_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (artist_id, source, kind, title_key) DO UPDATE SET
  external_id = excluded.external_id, name = excluded.name, cover_url = excluded.cover_url,
  release_date = excluded.release_date, total_tracks = excluded.total_tracks, state = excluded.state;

-- name: ListReleasesForUser :many
-- Releases of the artists a user follows between two dates, newest first.
-- Dates compare as text, so a bare year never counts as recent.
SELECT r.*, a.name AS artist_name, a.artist_key
FROM artist_releases r
JOIN artist_follows f ON f.artist_id = r.artist_id
JOIN followed_artists a ON a.id = r.artist_id
WHERE f.user_id = sqlc.arg('user_id')
  AND r.release_date >= sqlc.arg('since') AND r.release_date <= sqlc.arg('until')
ORDER BY r.release_date DESC, r.name, r.source
LIMIT sqlc.arg('max');

-- name: InsertReleaseAlert :exec
INSERT OR IGNORE INTO release_alerts (user_id, artist_id, kind, title_key, source, created_at) VALUES (?,?,?,?,?,?);

-- name: ListUsersWithWaitingAlerts :many
SELECT DISTINCT user_id FROM release_alerts WHERE notified_at = 0;

-- name: LastReleaseAlertTime :one
SELECT CAST(COALESCE(MAX(notified_at), 0) AS INTEGER) FROM release_alerts WHERE user_id = ?;

-- name: ListWaitingReleaseAlerts :many
-- Waiting alerts of a user for artists they still follow.
SELECT r.*, a.name AS artist_name
FROM release_alerts l
JOIN artist_follows f ON f.user_id = l.user_id AND f.artist_id = l.artist_id
JOIN followed_artists a ON a.id = l.artist_id
JOIN artist_releases r ON r.artist_id = l.artist_id AND r.source = l.source AND r.kind = l.kind AND r.title_key = l.title_key
WHERE l.user_id = ? AND l.notified_at = 0
ORDER BY r.release_date DESC, a.name, r.name;

-- name: MarkReleaseAlertsNotified :exec
UPDATE release_alerts SET notified_at = ? WHERE user_id = ? AND notified_at = 0;

-- name: GetFollowPrefs :one
SELECT * FROM follow_prefs WHERE user_id = ?;

-- name: UpsertFollowPrefs :exec
INSERT INTO follow_prefs (user_id, notify, updated_at) VALUES (?,?,?)
ON CONFLICT (user_id) DO UPDATE SET notify = excluded.notify, updated_at = excluded.updated_at;

-- name: DeleteWaitingReleaseAlerts :exec
DELETE FROM release_alerts WHERE user_id = ? AND notified_at = 0;

-- name: ListArtistExternalsByKeys :many
SELECT * FROM artist_external WHERE external_id != '' AND artist_key IN (sqlc.slice('keys'));

-- name: ListArtistExternalMaps :many
SELECT * FROM artist_external_map WHERE library_artist_id = ?;

-- name: ListLibraryArtistsByKeys :many
-- The library's id and picture for artist keys.
SELECT t.artist_key, CAST(MIN(t.artist_id) AS TEXT) AS artist_id,
  CAST(COALESCE(MIN(NULLIF(la.cover_art_id, '')), '') AS TEXT) AS cover_art_id
FROM library_tracks t
LEFT JOIN library_artists la ON la.artist_id = t.artist_id
WHERE t.artist_id != '' AND t.artist_key IN (sqlc.slice('keys'))
GROUP BY t.artist_key;

-- name: ListLibraryAlbumSizes :many
SELECT album_id, song_count FROM library_albums WHERE album_id IN (sqlc.slice('ids'));

-- name: RecheckFollowedArtist :exec
-- Brings an artist's next check forward for a new follower, unless the last
-- one was only just done or the source is failing.
UPDATE followed_artist_sources SET next_check_at = 0
WHERE artist_id = ? AND failures = 0 AND external_id != '' AND checked_at < ?;

-- name: SetFollowedArtistExternal :exec
INSERT INTO followed_artist_sources (artist_id, source, external_id) VALUES (?,?,?)
ON CONFLICT (artist_id, source) DO UPDATE SET external_id = excluded.external_id, next_check_at = 0, failures = 0;

-- name: DeleteOrphanReleaseAlerts :exec
-- Waiting alerts for artists the user has unfollowed since.
DELETE FROM release_alerts
WHERE release_alerts.user_id = ? AND release_alerts.notified_at = 0
  AND NOT EXISTS (SELECT 1 FROM artist_follows f WHERE f.user_id = release_alerts.user_id AND f.artist_id = release_alerts.artist_id);

-- name: RetryFailedArtistSources :exec
UPDATE followed_artist_sources SET next_check_at = 0 WHERE failures > 0;
