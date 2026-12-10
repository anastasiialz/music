CREATE TABLE library_likes (
    account_uid INTEGER NOT NULL CHECK (account_uid > 0),
    track_id TEXT NOT NULL CHECK (track_id <> ''),
    is_liked INTEGER NOT NULL CHECK (is_liked IN (0, 1)),
    added_at_ns INTEGER,
    PRIMARY KEY (account_uid, track_id)
) STRICT;

CREATE TABLE library_like_events (
    account_uid INTEGER NOT NULL,
    track_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('added', 'removed')),
    observed_at_ns INTEGER NOT NULL,
    occurred_at_ns INTEGER,
    previous_sync_at_ns INTEGER,
    PRIMARY KEY (account_uid, track_id, observed_at_ns),
    FOREIGN KEY (account_uid, track_id) REFERENCES library_likes (account_uid, track_id)
) STRICT;

CREATE TABLE listening_history (
    account_uid INTEGER NOT NULL CHECK (account_uid > 0),
    entry_key TEXT NOT NULL CHECK (entry_key <> ''),
    track_id TEXT NOT NULL CHECK (track_id <> ''),
    played_on TEXT NOT NULL,
    played_at_ns INTEGER,
    play_source TEXT NOT NULL,
    PRIMARY KEY (account_uid, entry_key)
) STRICT;

CREATE TABLE library_sync (
    account_uid INTEGER NOT NULL CHECK (account_uid > 0),
    source TEXT NOT NULL CHECK (source IN ('likes', 'listening_history')),
    last_success_at_ns INTEGER NOT NULL,
    PRIMARY KEY (account_uid, source)
) STRICT;
