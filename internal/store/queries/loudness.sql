-- name: ListTrackLoudness :many
SELECT * FROM track_loudness WHERE library_track_id IN (sqlc.slice('ids'));

-- name: UpsertTrackLoudness :exec
INSERT INTO track_loudness (library_track_id, gain_db, source, error, measured_at)
VALUES (?,?,?,?,?)
ON CONFLICT (library_track_id) DO UPDATE SET
  gain_db = excluded.gain_db, source = excluded.source, error = excluded.error, measured_at = excluded.measured_at;
