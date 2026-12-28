-- +goose Up
-- known has a bit for each count that the sender gave: 1 input, 2 output,
-- 4 cw5m, 8 cw1h, 16 cr. The others are 0 because they aren't known.
-- stored_at is when the row came in; 0 when not known.
ALTER TABLE messages ADD COLUMN known INTEGER NOT NULL DEFAULT 31;
ALTER TABLE messages ADD COLUMN stored_at INTEGER NOT NULL DEFAULT 0;
-- What earlier senders left out was stored as 0. Only Claude's responses are
-- known to have been measured for cache writes.
-- 1 when a certificate named the machine, not only the push. Not known of
-- earlier rows.
ALTER TABLE messages ADD COLUMN proven INTEGER NOT NULL DEFAULT 0;
UPDATE messages SET known = 19 WHERE provider <> 'claude' AND cw5m = 0 AND cw1h = 0;

-- 1 when the feed's tokens are counted from its turns.
ALTER TABLE turns ADD COLUMN counted INTEGER NOT NULL DEFAULT 0;
UPDATE turns SET counted = 1 WHERE provider NOT IN ('openai-chatgpt', 'agy') AND runtime IN ('adjutant-native', 'adjutant-openai');

-- agy has a scanner on every runtime, so its responses count and not its turns,
-- which stay in the table turns.
DELETE FROM messages WHERE provider = 'agy' AND kind = 'turn';
UPDATE messages SET kind = 'response' WHERE provider = 'agy' AND kind = 'copy';
UPDATE window_memory SET data = json_remove(data, '$.shares') WHERE provider = 'agy';

-- For when usage was last stored, by what a caller may read.
CREATE INDEX messages_stored ON messages (stored_at) WHERE kind = 'response';
CREATE INDEX messages_team_stored ON messages (flow_team_id, stored_at) WHERE kind = 'response';
CREATE INDEX messages_machine_stored ON messages (machine, stored_at) WHERE kind = 'response' AND proven;
CREATE INDEX turns_stored ON turns (received_at);
CREATE INDEX turns_team_stored ON turns (flow_team_id, received_at);
CREATE INDEX turns_source_stored ON turns (source, received_at);

-- +goose Down
DROP INDEX turns_source_stored;
DROP INDEX turns_team_stored;
DROP INDEX turns_stored;
DROP INDEX messages_machine_stored;
DROP INDEX messages_team_stored;
DROP INDEX messages_stored;
ALTER TABLE turns DROP COLUMN counted;
ALTER TABLE messages DROP COLUMN proven;
ALTER TABLE messages DROP COLUMN stored_at;
ALTER TABLE messages DROP COLUMN known;
