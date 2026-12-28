-- +goose Up
-- What each record's sender said of the agent and the run; '' when not known.
-- kind is 'response', 'turn' for a turn whose tokens count because its feed has
-- no scanner, or 'copy' for a response of such a feed, which doesn't count.
ALTER TABLE messages ADD COLUMN kind TEXT NOT NULL DEFAULT 'response' CHECK (kind IN ('response', 'turn', 'copy'));
ALTER TABLE messages ADD COLUMN agent_id           TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN runtime            TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN flow_team_id       TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN flow_project_id    TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN flow_instance_id   TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN flow_work_item_id  TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN flow_worker_run_id TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN turn_id            TEXT NOT NULL DEFAULT '';

ALTER TABLE limits ADD COLUMN agent_id           TEXT NOT NULL DEFAULT '';
ALTER TABLE limits ADD COLUMN runtime            TEXT NOT NULL DEFAULT '';
ALTER TABLE limits ADD COLUMN flow_team_id       TEXT NOT NULL DEFAULT '';
ALTER TABLE limits ADD COLUMN flow_project_id    TEXT NOT NULL DEFAULT '';
ALTER TABLE limits ADD COLUMN flow_instance_id   TEXT NOT NULL DEFAULT '';
ALTER TABLE limits ADD COLUMN flow_work_item_id  TEXT NOT NULL DEFAULT '';
ALTER TABLE limits ADD COLUMN flow_worker_run_id TEXT NOT NULL DEFAULT '';
ALTER TABLE limits ADD COLUMN turn_id            TEXT NOT NULL DEFAULT '';

-- Every turn.finished event, once. Counts are NULL when not known; input
-- includes cached_input, and output includes reasoning.
CREATE TABLE turns (
    seq                INTEGER PRIMARY KEY,
    source             TEXT NOT NULL, -- the sender, by its certificate
    event_id           TEXT NOT NULL, -- its webhook-id
    received_at        INTEGER NOT NULL,
    finished_at        INTEGER NOT NULL,
    started_at         INTEGER NOT NULL, -- 0 when not known
    duration_ms        INTEGER,
    status             TEXT NOT NULL,
    provider           TEXT NOT NULL,
    account            TEXT NOT NULL,
    model              TEXT NOT NULL,
    session            TEXT NOT NULL,
    project            TEXT NOT NULL,
    agent_name         TEXT NOT NULL,
    harness            TEXT NOT NULL,
    input              INTEGER,
    cached_input       INTEGER,
    output             INTEGER,
    reasoning          INTEGER,
    total              INTEGER,
    agent_id           TEXT NOT NULL,
    runtime            TEXT NOT NULL,
    flow_team_id       TEXT NOT NULL,
    flow_project_id    TEXT NOT NULL,
    flow_instance_id   TEXT NOT NULL,
    flow_work_item_id  TEXT NOT NULL,
    flow_worker_run_id TEXT NOT NULL,
    turn_id            TEXT NOT NULL,
    UNIQUE (source, event_id)
) STRICT;
CREATE INDEX turns_finished ON turns (finished_at);
CREATE INDEX turns_account ON turns (source, provider, account, received_at);

-- Limits of accounts that their machine wasn't seen using yet. They affect
-- nothing until they move to limits, and are dropped at expires_at.
CREATE TABLE staged_limits (
    provider           TEXT NOT NULL,
    account            TEXT NOT NULL,
    at                 INTEGER NOT NULL,
    machine            TEXT NOT NULL, -- by its certificate
    session            TEXT NOT NULL,
    model              TEXT NOT NULL,
    code               TEXT NOT NULL,
    retry_at           INTEGER NOT NULL,
    resets_at          INTEGER NOT NULL,
    agent_id           TEXT NOT NULL,
    runtime            TEXT NOT NULL,
    flow_team_id       TEXT NOT NULL,
    flow_project_id    TEXT NOT NULL,
    flow_instance_id   TEXT NOT NULL,
    flow_work_item_id  TEXT NOT NULL,
    flow_worker_run_id TEXT NOT NULL,
    turn_id            TEXT NOT NULL,
    expires_at         INTEGER NOT NULL,
    PRIMARY KEY (provider, account, at, machine, session, model, code)
) STRICT, WITHOUT ROWID;
CREATE INDEX staged_limits_expiry ON staged_limits (expires_at);

-- +goose Down
DROP TABLE staged_limits;
DROP TABLE turns;
DELETE FROM messages WHERE kind <> 'response';
ALTER TABLE limits DROP COLUMN agent_id;
ALTER TABLE limits DROP COLUMN runtime;
ALTER TABLE limits DROP COLUMN flow_team_id;
ALTER TABLE limits DROP COLUMN flow_project_id;
ALTER TABLE limits DROP COLUMN flow_instance_id;
ALTER TABLE limits DROP COLUMN flow_work_item_id;
ALTER TABLE limits DROP COLUMN flow_worker_run_id;
ALTER TABLE limits DROP COLUMN turn_id;
ALTER TABLE messages DROP COLUMN agent_id;
ALTER TABLE messages DROP COLUMN runtime;
ALTER TABLE messages DROP COLUMN flow_team_id;
ALTER TABLE messages DROP COLUMN flow_project_id;
ALTER TABLE messages DROP COLUMN flow_instance_id;
ALTER TABLE messages DROP COLUMN flow_work_item_id;
ALTER TABLE messages DROP COLUMN flow_worker_run_id;
ALTER TABLE messages DROP COLUMN turn_id;
ALTER TABLE messages DROP COLUMN kind;
