-- Everything auth.DeleteUser removes, clears or hands over, run in one
-- transaction. A table that starts keeping data about a user needs a line here,
-- or a user_id that REFERENCES users(id) ON DELETE CASCADE.

-- name: DeleteNotificationsAboutUserRequests :exec
-- Managers were told about these requests, and the requests are going.
DELETE FROM notifications
WHERE request_id IN (SELECT id FROM requests WHERE requests.requested_by = ?);

-- name: DeleteRequestsByUser :exec
DELETE FROM requests WHERE requested_by = ?;

-- name: ClearRequestDecider :exec
UPDATE requests SET decided_by = NULL WHERE decided_by = ?;

-- name: ClearDownloadInitiator :exec
UPDATE download_jobs SET initiated_by = NULL WHERE initiated_by = ?;

-- name: DeleteUnusedInvitesByUser :exec
-- An open invite would let someone who was removed back in.
DELETE FROM invites WHERE created_by = ? AND used_at IS NULL;

-- name: ClearInviteCreator :exec
UPDATE invites SET created_by = NULL WHERE created_by = ?;

-- name: ClearInviteUser :exec
UPDATE invites SET used_by = NULL WHERE used_by = ?;

-- name: DeleteNotificationsForUser :exec
DELETE FROM notifications WHERE user_id = ?;

-- name: DeletePlaysForUser :exec
DELETE FROM plays WHERE user_id = ?;

-- name: DeleteListenEventsForUser :exec
DELETE FROM listen_events WHERE user_id = ?;

-- name: DeleteClientReceiptsForUser :exec
DELETE FROM client_receipts WHERE user_id = ?;

-- name: DeleteTasteSignalsForUser :exec
DELETE FROM taste_signals WHERE user_id = ?;

-- name: DeleteTasteFeedbackForUser :exec
DELETE FROM taste_feedback WHERE user_id = ?;

-- name: DeleteScrobbleQueueForUser :exec
DELETE FROM scrobble_queue WHERE user_id = ?;

-- name: DeleteScrobbleLinksForUser :exec
DELETE FROM scrobble_link WHERE user_id = ?;

-- name: DeleteMixesForUser :exec
DELETE FROM mixes WHERE user_id = ?;

-- name: DeleteDiscoverItemsForUser :exec
DELETE FROM discover_items WHERE user_id = ?;

-- name: DeleteDiscoverPrefsForUser :exec
DELETE FROM discover_prefs WHERE user_id = ?;

-- name: DeleteSettingsForUser :exec
-- The keys kept per user: where they were in their queue (internal/playback)
-- and both halves of a Discord link (internal/discord).
DELETE FROM settings
WHERE key = 'playback:' || CAST(sqlc.arg(user_id) AS TEXT)
   OR key = 'discord:user:' || CAST(sqlc.arg(user_id) AS TEXT)
   OR (key LIKE 'discord:link:%'
       AND CASE WHEN json_valid(value) THEN json_extract(value, '$.reverbUserId') END = CAST(sqlc.arg(user_id) AS TEXT));

-- name: ForgetWhoAddedTracks :exec
-- Takes the user off the songs they added, in every playlist. addedAt stays: it
-- is what marks a song as added here (see internal/playlistsync).
UPDATE synced_playlists
SET revision = revision + 1,
    tracks_json = (
      SELECT json_group_array(json(CASE WHEN json_extract(t.value, '$.addedBy') = CAST(sqlc.arg(user_id) AS TEXT)
                                        THEN json_remove(t.value, '$.addedBy') ELSE t.value END))
      FROM (SELECT value FROM json_each(synced_playlists.tracks_json) ORDER BY key) t
    )
WHERE json_valid(tracks_json) AND tracks_json LIKE '%"addedBy":"' || CAST(sqlc.arg(user_id) AS TEXT) || '"%';

-- name: DeletePlaylistMembershipsForUser :exec
DELETE FROM playlist_members WHERE user_id = ?;

-- name: DropOwnerFromMovedPlaylists :exec
-- The server owner is about to own these, so they stop being a guest on them.
DELETE FROM playlist_members
WHERE user_id IN (SELECT u.id FROM users u WHERE u.is_owner = 1)
  AND playlist_id IN (SELECT p.id FROM synced_playlists p WHERE p.owner_user_id = sqlc.arg(user_id));

-- name: MovePlaylistsToServerOwner :exec
UPDATE synced_playlists
SET owner_user_id = (SELECT id FROM users WHERE is_owner = 1 ORDER BY created_at LIMIT 1)
WHERE owner_user_id = sqlc.arg(user_id);
