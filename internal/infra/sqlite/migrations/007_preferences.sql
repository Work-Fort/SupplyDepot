-- +goose Up
-- What each caller set for its own view of the UI.
CREATE TABLE user_preferences (
    principal_type TEXT NOT NULL CHECK (principal_type IN ('user', 'mtls', 'key')),
    principal      TEXT NOT NULL CHECK (principal <> ''),
    monthly_target_usd_micros INTEGER CHECK (monthly_target_usd_micros IS NULL OR monthly_target_usd_micros > 0),
    updated_at     INTEGER NOT NULL, -- Unix milliseconds
    PRIMARY KEY (principal_type, principal)
) STRICT;

-- +goose Down
DROP TABLE user_preferences;
