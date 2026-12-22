-- name: CreateSession :exec
INSERT INTO sessions (id, token_hash, user_id, created_at, expires_at, last_seen, device_name, device_kind)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetSession :one
SELECT * FROM sessions WHERE token_hash = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = ?;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at < ?;

-- name: DeleteSessionsForUserExcept :exec
DELETE FROM sessions WHERE user_id = ? AND token_hash <> ?;

-- name: BackfillSessionUser :exec
UPDATE sessions SET user_id = ? WHERE user_id IS NULL;

-- name: ListSessionsForUser :many
SELECT * FROM sessions WHERE user_id = ? AND expires_at >= ? ORDER BY last_seen DESC, created_at DESC;

-- name: TouchSession :exec
UPDATE sessions SET last_seen = ? WHERE id = ?;

-- name: RenewSession :exec
UPDATE sessions SET last_seen = ?, expires_at = ? WHERE id = ?;

-- name: DeleteSessionForUser :execrows
DELETE FROM sessions WHERE id = ? AND user_id = ?;

-- name: DeleteSessionsForUser :exec
DELETE FROM sessions WHERE user_id = ?;

-- name: SessionLive :one
-- Whether a session is still signed in and its account is enabled.
SELECT EXISTS (
  SELECT 1 FROM sessions s JOIN users u ON u.id = s.user_id
  WHERE s.id = ? AND s.expires_at >= ? AND u.disabled = 0
);
