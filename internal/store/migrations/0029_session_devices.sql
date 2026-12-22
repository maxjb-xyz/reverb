-- +goose Up
-- What each session belongs to, for the "Where you're signed in" list.
-- Sessions from before this keep empty values.
ALTER TABLE sessions ADD COLUMN device_name TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN device_kind TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE sessions DROP COLUMN device_kind;
ALTER TABLE sessions DROP COLUMN device_name;
