-- +goose Up
CREATE TABLE archive_meta (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    context_label TEXT NOT NULL,
    native_format TEXT NOT NULL
) STRICT;

CREATE TABLE conversations (
    id TEXT PRIMARY KEY NOT NULL CHECK (length(id) BETWEEN 1 AND 128),
    revision TEXT NOT NULL CHECK (length(revision) = 32),
    payload BLOB NOT NULL CHECK (length(payload) BETWEEN 1 AND 16777216),
    checksum BLOB NOT NULL CHECK (length(checksum) = 32)
) STRICT;
