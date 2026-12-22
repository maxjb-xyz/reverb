-- name: UpsertLibraryTrack :exec
INSERT INTO library_tracks (library_track_id, title, artist, artist_key, artist_id, album, album_id, cover_art_id,
  track_number, disc_number, duration_ms, bit_rate, suffix, content_type, isrc, year, genres, added_at, epoch,
  album_artist, album_artist_id, track_gain, track_peak, album_gain, album_peak, search_key, doc_id, changed_seq,
  sort_key, artist_sort)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (library_track_id) DO UPDATE SET
  title = excluded.title, artist = excluded.artist, artist_key = excluded.artist_key, artist_id = excluded.artist_id,
  album = excluded.album, album_id = excluded.album_id, cover_art_id = excluded.cover_art_id,
  track_number = excluded.track_number, disc_number = excluded.disc_number, duration_ms = excluded.duration_ms,
  bit_rate = excluded.bit_rate, suffix = excluded.suffix, content_type = excluded.content_type, isrc = excluded.isrc,
  year = excluded.year, genres = excluded.genres, added_at = excluded.added_at, epoch = excluded.epoch,
  album_artist = excluded.album_artist, album_artist_id = excluded.album_artist_id,
  track_gain = excluded.track_gain, track_peak = excluded.track_peak,
  album_gain = excluded.album_gain, album_peak = excluded.album_peak,
  search_key = excluded.search_key, doc_id = excluded.doc_id, changed_seq = excluded.changed_seq,
  sort_key = excluded.sort_key, artist_sort = excluded.artist_sort;

-- name: DeleteLibraryTrackGenres :exec
DELETE FROM library_track_genres WHERE library_track_id = ?;

-- name: InsertLibraryTrackGenre :exec
INSERT OR IGNORE INTO library_track_genres (library_track_id, genre_key) VALUES (?, ?);

-- name: ListLibraryTrackDocs :many
SELECT library_track_id, doc_id FROM library_tracks;

-- name: DeleteLibraryTrack :exec
DELETE FROM library_tracks WHERE library_track_id = ?;

-- name: MaxLibraryTrackDoc :one
SELECT CAST(COALESCE(MAX(doc_id), 0) AS INTEGER) FROM library_tracks;

-- name: DeleteAllLibraryTracks :exec
DELETE FROM library_tracks;

-- name: DeleteOrphanLibraryTrackGenres :exec
DELETE FROM library_track_genres
WHERE library_track_id NOT IN (SELECT library_track_id FROM library_tracks);

-- name: CountLibraryIndex :one
SELECT COUNT(*) AS tracks, COUNT(DISTINCT artist_key) AS artists FROM library_tracks;

-- name: GetLibraryTrack :one
SELECT * FROM library_tracks WHERE library_track_id = ?;

-- name: ListLibraryArtistKeys :many
SELECT artist_key, CAST(MIN(artist) AS TEXT) AS name, COUNT(*) AS tracks
FROM library_tracks WHERE artist_key != ''
GROUP BY artist_key ORDER BY COUNT(*) DESC;

-- name: ListArtistsNeedingSimilar :many
-- Library artists whose external link for a source is missing or older than
-- the cutoff, biggest artists first so the map is useful early.
SELECT t.artist_key, CAST(MIN(t.artist) AS TEXT) AS name, COUNT(*) AS tracks
FROM library_tracks t
LEFT JOIN artist_external e ON e.artist_key = t.artist_key AND e.source = ?
WHERE t.artist_key != '' AND (e.artist_key IS NULL OR e.fetched_at < ?)
GROUP BY t.artist_key
ORDER BY COUNT(*) DESC
LIMIT ?;

-- name: UpsertArtistExternal :exec
INSERT INTO artist_external (artist_key, source, external_id, name, fetched_at) VALUES (?,?,?,?,?)
ON CONFLICT (artist_key, source) DO UPDATE SET
  external_id = excluded.external_id, name = excluded.name, fetched_at = excluded.fetched_at;

-- name: GetArtistExternal :one
SELECT * FROM artist_external WHERE artist_key = ? AND source = ?;

-- name: DeleteArtistSimilar :exec
DELETE FROM artist_similar WHERE artist_key = ? AND source = ?;

-- name: InsertArtistSimilar :exec
INSERT OR REPLACE INTO artist_similar (artist_key, source, similar_key, similar_name, similar_external_id, similar_image, rank, fetched_at)
VALUES (?,?,?,?,?,?,?,?);

-- name: ListSimilarArtists :many
SELECT s.similar_key, s.similar_name, s.similar_external_id, s.similar_image, s.rank, s.source,
       CAST((SELECT COUNT(*) FROM library_tracks t WHERE t.artist_key = s.similar_key) AS INTEGER) AS owned_tracks,
       CAST(COALESCE((SELECT MIN(t.artist_id) FROM library_tracks t WHERE t.artist_key = s.similar_key), '') AS TEXT) AS library_artist_id
FROM artist_similar s
WHERE s.artist_key = ?
ORDER BY s.rank, s.source;

-- name: CountArtistsWithSimilar :one
SELECT COUNT(DISTINCT artist_key) FROM artist_similar;

-- name: ListLibraryTracksByArtistKeys :many
SELECT * FROM library_tracks WHERE artist_key IN (sqlc.slice('keys'));

-- name: ListLibraryTracksByGenre :many
SELECT t.* FROM library_tracks t
JOIN library_track_genres g ON g.library_track_id = t.library_track_id
WHERE g.genre_key = ?
ORDER BY RANDOM()
LIMIT ?;

-- name: ListLibraryTracksByYearRange :many
SELECT * FROM library_tracks WHERE year >= ? AND year <= ? ORDER BY RANDOM() LIMIT ?;

-- name: ListRecentlyAddedLibraryTracks :many
SELECT * FROM library_tracks WHERE added_at > 0 ORDER BY added_at DESC LIMIT ?;

-- name: ListLibraryGenres :many
SELECT genre_key, COUNT(*) AS tracks FROM library_track_genres
GROUP BY genre_key ORDER BY COUNT(*) DESC LIMIT ?;

-- name: ListLibraryTrackGenreKeys :many
SELECT genre_key FROM library_track_genres WHERE library_track_id = ? ORDER BY genre_key;

-- name: ListLibraryTracksByIDs :many
SELECT * FROM library_tracks WHERE library_track_id IN (sqlc.slice('ids'));

-- name: ListRandomLibraryTracks :many
SELECT * FROM library_tracks ORDER BY RANDOM() LIMIT ?;

-- name: ListGenresForArtistKeys :many
-- The genres a set of artists' tracks carry, most common first: how the
-- engine turns a user's favourite artists into genre stations.
SELECT g.genre_key, COUNT(*) AS tracks
FROM library_track_genres g
JOIN library_tracks t ON t.library_track_id = g.library_track_id
WHERE t.artist_key IN (sqlc.slice('keys'))
GROUP BY g.genre_key ORDER BY COUNT(*) DESC LIMIT ?;

-- name: GetLibraryIndexState :one
SELECT * FROM library_index_state WHERE id = 1;

-- name: UpdateLibraryIndexState :exec
UPDATE library_index_state
SET backend = ?, generation = ?, seq = ?, pruned_seq = ?, complete = ?, doc_version = ?
WHERE id = 1;

-- name: ListChangedLibraryTracks :many
-- The change feed: tracks changed after a feed position, oldest change first.
SELECT * FROM library_tracks WHERE changed_seq > ? ORDER BY changed_seq LIMIT ?;

-- name: ListLibraryTombstones :many
SELECT * FROM library_tombstones WHERE seq > ? ORDER BY seq LIMIT ?;

-- name: UpsertLibraryTombstone :exec
INSERT INTO library_tombstones (library_track_id, seq, deleted_at) VALUES (?,?,?)
ON CONFLICT (library_track_id) DO UPDATE SET seq = excluded.seq, deleted_at = excluded.deleted_at;

-- name: DeleteLibraryTombstone :exec
DELETE FROM library_tombstones WHERE library_track_id = ?;

-- name: MaxLibraryTombstoneSeqBefore :one
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) FROM library_tombstones WHERE deleted_at < ?;

-- name: DeleteLibraryTombstonesThrough :exec
DELETE FROM library_tombstones WHERE seq <= ?;

-- name: ListLibraryAlbums :many
SELECT * FROM library_albums;

-- name: UpsertLibraryAlbum :exec
INSERT INTO library_albums (doc_id, album_id, name, artist, artist_id, cover_art_id, year, song_count, duration_ms, search_key,
  sort_key, artist_sort, added_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (doc_id) DO UPDATE SET
  name = excluded.name, artist = excluded.artist, artist_id = excluded.artist_id, cover_art_id = excluded.cover_art_id,
  year = excluded.year, song_count = excluded.song_count, duration_ms = excluded.duration_ms, search_key = excluded.search_key,
  sort_key = excluded.sort_key, artist_sort = excluded.artist_sort, added_at = excluded.added_at;

-- name: DeleteLibraryAlbum :exec
DELETE FROM library_albums WHERE doc_id = ?;

-- name: DeleteAllLibraryAlbums :exec
DELETE FROM library_albums;

-- name: ListLibraryArtists :many
SELECT * FROM library_artists;

-- name: UpsertLibraryArtist :exec
INSERT INTO library_artists (doc_id, artist_id, name, cover_art_id, album_count, search_key, sort_key, listed)
VALUES (?,?,?,?,?,?,?,?)
ON CONFLICT (doc_id) DO UPDATE SET
  name = excluded.name, cover_art_id = excluded.cover_art_id, album_count = excluded.album_count, search_key = excluded.search_key,
  sort_key = excluded.sort_key, listed = excluded.listed;

-- name: DeleteLibraryArtist :exec
DELETE FROM library_artists WHERE doc_id = ?;

-- name: DeleteAllLibraryArtists :exec
DELETE FROM library_artists;

-- name: ListLibraryTracksByDocs :many
SELECT * FROM library_tracks WHERE doc_id IN (sqlc.slice('docs'));

-- name: ListLibraryAlbumsByDocs :many
SELECT * FROM library_albums WHERE doc_id IN (sqlc.slice('docs'));

-- name: ListLibraryArtistsByDocs :many
SELECT * FROM library_artists WHERE doc_id IN (sqlc.slice('docs'));

-- name: ListLibraryTrackDocsByKey :many
-- Tracks whose folded title starts with a key: >= key and < its upper bound.
SELECT doc_id FROM library_tracks
WHERE search_key >= sqlc.arg('key') AND search_key < sqlc.arg('upper') AND doc_id > 0
ORDER BY search_key, doc_id LIMIT sqlc.arg('max');

-- name: ListLibraryAlbumDocsByKey :many
SELECT doc_id FROM library_albums
WHERE search_key >= sqlc.arg('key') AND search_key < sqlc.arg('upper')
ORDER BY search_key, doc_id LIMIT sqlc.arg('max');

-- name: ListLibraryArtistDocsByKey :many
SELECT doc_id FROM library_artists
WHERE search_key >= sqlc.arg('key') AND search_key < sqlc.arg('upper')
ORDER BY search_key, doc_id LIMIT sqlc.arg('max');

-- name: ListGenreAlbums :many
SELECT genre_key, album_id, tracks FROM library_album_genres;

-- name: UpsertGenreAlbum :exec
INSERT INTO library_album_genres (genre_key, album_id, tracks) VALUES (?,?,?)
ON CONFLICT (genre_key, album_id) DO UPDATE SET tracks = excluded.tracks;

-- name: DeleteGenreAlbum :exec
DELETE FROM library_album_genres WHERE genre_key = ? AND album_id = ?;

-- name: DeleteAllGenreAlbums :exec
DELETE FROM library_album_genres;

-- name: ListBrowseGenres :many
SELECT * FROM library_genres ORDER BY tracks DESC, genre_key;

-- name: InsertBrowseGenre :exec
INSERT INTO library_genres (genre_key, label, tracks, albums, cover_art_id) VALUES (?,?,?,?,?);

-- name: DeleteAllBrowseGenres :exec
DELETE FROM library_genres;

-- name: ListAlbumDecades :many
-- cover_art_id comes from the row MAX picks: the decade's newest arrival.
SELECT CAST(year / 10 * 10 AS INTEGER) AS decade, COUNT(*) AS albums, MAX(added_at) AS newest, cover_art_id
FROM library_albums WHERE year > 0 GROUP BY decade ORDER BY decade DESC;

-- name: ListTrackDecades :many
SELECT CAST(year / 10 * 10 AS INTEGER) AS decade, COUNT(*) AS tracks
FROM library_tracks WHERE year > 0 GROUP BY decade ORDER BY decade DESC;

-- name: ListLibraryTracksByTitle :many
-- Songs by one artist with this folded title: where a play in the listening
-- history points in today's library.
SELECT * FROM library_tracks WHERE search_key = ? AND artist_key = ? ORDER BY library_track_id LIMIT 20;

-- name: ListLibraryAlbumsByName :many
SELECT * FROM library_albums WHERE search_key = ? ORDER BY album_id LIMIT 20;

-- name: ListLibraryArtistsByName :many
SELECT * FROM library_artists WHERE search_key = ? ORDER BY artist_id LIMIT 20;

-- name: GetLibraryArtist :one
SELECT * FROM library_artists WHERE artist_id = ?;
