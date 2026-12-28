-- +goose Up
CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

CREATE TABLE grants (
    principal_type TEXT NOT NULL CHECK (principal_type IN ('user', 'mtls')),
    principal      TEXT NOT NULL CHECK (principal <> ''),
    role           TEXT NOT NULL CHECK (role IN ('super_admin')),
    created_at     INTEGER NOT NULL, -- Unix milliseconds
    PRIMARY KEY (principal_type, principal, role)
) STRICT;

-- +goose Down
DROP TABLE grants;
DROP TABLE meta;
