-- name: GetSetting :one
SELECT value FROM settings WHERE key = ?;

-- name: UpsertSetting :exec
INSERT INTO settings (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value;

-- name: SavePlaybackState :exec
-- Saves happen in the background, so one can come after the account was
-- deleted. It must not bring the row back.
INSERT INTO settings (key, value)
SELECT CAST(sqlc.arg(key) AS TEXT), CAST(sqlc.arg(value) AS TEXT)
WHERE EXISTS (SELECT 1 FROM users WHERE 'playback:' || users.id = CAST(sqlc.arg(key) AS TEXT))
ON CONFLICT(key) DO UPDATE SET value = excluded.value;
