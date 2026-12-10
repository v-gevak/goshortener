-- +goose Up
ALTER TABLE links ADD COLUMN deleted_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE links DROP COLUMN deleted_at;
