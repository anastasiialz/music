CREATE TABLE track_identities (
    track_id TEXT NOT NULL PRIMARY KEY CHECK (track_id <> ''),
    title TEXT NOT NULL,
    artists TEXT NOT NULL,
    title_at_ns INTEGER NOT NULL,
    artists_at_ns INTEGER NOT NULL
) STRICT;
