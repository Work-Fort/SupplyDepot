-- +goose Up
-- One session's responses in their order, for what it ever used.
CREATE INDEX messages_history ON messages (provider, machine, session, at, id) WHERE session IS NOT NULL;

-- +goose Down
DROP INDEX messages_history;
