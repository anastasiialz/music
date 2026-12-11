CREATE TABLE collection_references (
    account_uid INTEGER NOT NULL,
    track_id TEXT NOT NULL,
    identity TEXT NOT NULL,
    data TEXT NOT NULL,
    checked_at_ns INTEGER NOT NULL,
    PRIMARY KEY (account_uid, track_id),
    FOREIGN KEY (account_uid, track_id) REFERENCES library_likes (account_uid, track_id)
) STRICT;
