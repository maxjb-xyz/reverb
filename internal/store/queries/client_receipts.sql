-- name: InsertClientReceipt :execrows
-- Claims a client id for the user. Zero rows means it was already claimed.
INSERT INTO client_receipts (user_id, kind, client_id, ref_id, created_at)
VALUES (?,?,?,?,?)
ON CONFLICT (user_id, kind, client_id) DO NOTHING;

-- name: GetClientReceipt :one
SELECT ref_id FROM client_receipts WHERE user_id = ? AND kind = ? AND client_id = ?;
