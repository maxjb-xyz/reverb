-- +goose Up
-- client_receipts remembers which client-supplied ids have been handled, so a
-- retried play or listen report is counted once. Ids are scoped to the user.
-- The row outlives the play it points at: a play the user deleted from their
-- history does not come back when a late retry arrives.
CREATE TABLE client_receipts (
  user_id    TEXT NOT NULL,
  kind       TEXT NOT NULL, -- play | listen
  client_id  TEXT NOT NULL,
  ref_id     TEXT NOT NULL, -- plays.id or listen_events.id
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, kind, client_id)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE client_receipts;
