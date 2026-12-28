-- +goose Up
-- known has a bit for each count that the sender gave: 1 input, 2 output,
-- 4 cw5m, 8 cw1h, 16 cr. The others are 0 because they aren't known.
-- stored_at is when the row came in; 0 when not known.
ALTER TABLE messages ADD COLUMN known INTEGER NOT NULL DEFAULT 31;
ALTER TABLE messages ADD COLUMN stored_at INTEGER NOT NULL DEFAULT 0;
-- What earlier senders left out was stored as 0. Only Claude's responses are
-- known to have been measured for cache writes.
UPDATE messages SET known = 19 WHERE provider <> 'claude' AND cw5m = 0 AND cw1h = 0;

-- 1 when the feed's tokens are counted from its turns.
ALTER TABLE turns ADD COLUMN counted INTEGER NOT NULL DEFAULT 0;
UPDATE turns SET counted = 1 WHERE provider <> 'openai-chatgpt' AND runtime IN ('adjutant-native', 'adjutant-openai');

-- For when usage was last stored, by what a caller may read.
CREATE INDEX messages_stored ON messages (stored_at) WHERE kind = 'response';
CREATE INDEX messages_team_stored ON messages (flow_team_id, stored_at) WHERE kind = 'response';
CREATE INDEX messages_agent_stored ON messages (agent_id, stored_at) WHERE kind = 'response';
CREATE INDEX turns_stored ON turns (received_at);
CREATE INDEX turns_team_stored ON turns (flow_team_id, received_at);
CREATE INDEX turns_agent_stored ON turns (agent_id, received_at);

-- +goose Down
DROP INDEX turns_agent_stored;
DROP INDEX turns_team_stored;
DROP INDEX turns_stored;
DROP INDEX messages_agent_stored;
DROP INDEX messages_team_stored;
DROP INDEX messages_stored;
ALTER TABLE turns DROP COLUMN counted;
ALTER TABLE messages DROP COLUMN stored_at;
ALTER TABLE messages DROP COLUMN known;
