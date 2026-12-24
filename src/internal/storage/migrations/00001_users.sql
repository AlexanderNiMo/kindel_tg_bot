-- +goose Up
CREATE TABLE users (
    telegram_id INTEGER PRIMARY KEY,
    settings BLOB NOT NULL DEFAULT (jsonb('{}'))
        CHECK (json_valid(settings, 8) AND json_type(settings) = 'object')
) STRICT;

-- +goose Down
DROP TABLE users;
