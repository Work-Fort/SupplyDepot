-- +goose Up
-- Every version of the policy; the newest is in force. Without any, nobody but
-- the super admins and the access keys may do anything.
CREATE TABLE policy_revisions (
    revision         INTEGER PRIMARY KEY AUTOINCREMENT,
    sha256           TEXT NOT NULL,
    document         TEXT NOT NULL,
    created_by       TEXT NOT NULL,
    note             TEXT NOT NULL,
    created_at       INTEGER NOT NULL, -- Unix milliseconds
    rolled_back_from INTEGER REFERENCES policy_revisions (revision)
) STRICT;

-- The last team directory that Hive sent.
CREATE TABLE hive_directory (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    source     TEXT NOT NULL,    -- the Hive it came from
    checked_at INTEGER NOT NULL, -- when Hive last said that it holds, in Unix milliseconds
    data       TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE hive_directory;
DROP TABLE policy_revisions;
