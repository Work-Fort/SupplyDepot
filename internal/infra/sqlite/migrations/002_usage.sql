-- +goose Up
-- Times are Unix milliseconds. rev numbers the push that last wrote a row, so
-- that a reader can ask for what changed.
CREATE TABLE messages (
    seq      INTEGER PRIMARY KEY,
    provider TEXT NOT NULL,
    id       TEXT NOT NULL,
    at       INTEGER NOT NULL,
    project  TEXT NOT NULL,
    session  TEXT,
    model    TEXT,
    family   TEXT,
    input    INTEGER NOT NULL,
    output   INTEGER NOT NULL,
    cw5m     INTEGER NOT NULL,
    cw1h     INTEGER NOT NULL,
    cr       INTEGER NOT NULL,
    account  TEXT NOT NULL DEFAULT '', -- '' when not known
    machine  TEXT NOT NULL DEFAULT '', -- '' when not known; only its machine corrects a row
    rev      INTEGER NOT NULL,
    UNIQUE (provider, id)
) STRICT;
CREATE INDEX messages_rev ON messages (rev);
CREATE INDEX messages_at ON messages (at);
CREATE INDEX messages_account ON messages (provider, account, machine, at);
CREATE INDEX messages_project ON messages (provider, project, account);
CREATE INDEX messages_session ON messages (provider, machine, session, at) WHERE account <> '';

CREATE TABLE readings (
    seq       INTEGER PRIMARY KEY,
    provider  TEXT NOT NULL,
    machine   TEXT NOT NULL,
    account   TEXT NOT NULL,
    at        INTEGER NOT NULL,
    source    TEXT NOT NULL,
    window    TEXT NOT NULL,
    percent   REAL NOT NULL,
    resets_at INTEGER NOT NULL,
    session   TEXT NOT NULL,
    rev       INTEGER NOT NULL,
    UNIQUE (provider, machine, account, at, source, window)
) STRICT;
CREATE INDEX readings_rev ON readings (rev);
CREATE INDEX readings_at ON readings (at);

CREATE TABLE limits (
    provider  TEXT NOT NULL,
    account   TEXT NOT NULL,
    at        INTEGER NOT NULL,
    machine   TEXT NOT NULL,
    session   TEXT NOT NULL,
    model     TEXT NOT NULL,
    code      TEXT NOT NULL,
    retry_at  INTEGER NOT NULL,
    resets_at INTEGER NOT NULL,
    PRIMARY KEY (provider, account, at, machine, session, model, code)
) STRICT, WITHOUT ROWID;

CREATE TABLE machines (
    machine   TEXT PRIMARY KEY,
    last_push INTEGER NOT NULL
) STRICT;

-- Access keys, by the SHA-256 of each.
CREATE TABLE hub_keys (
    name    TEXT PRIMARY KEY,
    hash    TEXT NOT NULL UNIQUE,
    created INTEGER NOT NULL,
    revoked INTEGER
) STRICT;

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

-- 'rev' is the last push; 'shares.<provider>' moves on when a correction makes
-- the provider's held shares wrong.
CREATE TABLE counters (
    name  TEXT PRIMARY KEY,
    value INTEGER NOT NULL
) STRICT;

-- What reports remember between calls: the fit and the shares of a window.
CREATE TABLE window_memory (
    provider TEXT NOT NULL,
    account  TEXT NOT NULL,
    window   TEXT NOT NULL,
    data     TEXT NOT NULL,
    PRIMARY KEY (provider, account, window)
) STRICT;

-- +goose Down
DROP TABLE window_memory;
DROP TABLE counters;
DROP TABLE settings;
DROP TABLE hub_keys;
DROP TABLE machines;
DROP TABLE limits;
DROP TABLE readings;
DROP TABLE messages;
