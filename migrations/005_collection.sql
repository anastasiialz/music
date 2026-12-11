CREATE TABLE collection_catalog (
    account_uid INTEGER NOT NULL,
    track_id TEXT NOT NULL,
    observed_at_ns INTEGER NOT NULL,
    last_card TEXT NOT NULL,
    saved_card TEXT,
    changed INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (account_uid, track_id),
    FOREIGN KEY (account_uid, track_id) REFERENCES library_likes (account_uid, track_id)
) STRICT;

-- Expand each account's snapshot once, then look up each card's like by key.
-- With inner joins SQLite can start from likes and reparse the snapshot per track.
INSERT OR IGNORE INTO collection_catalog (account_uid, track_id, observed_at_ns, last_card)
SELECT l.account_uid, l.track_id, s.last_success_at_ns, card.value
FROM library_catalog c
JOIN library_sync s ON s.account_uid = c.account_uid AND s.source = 'likes'
CROSS JOIN json_each(c.data, '$.tracks') card
CROSS JOIN library_likes l
WHERE l.account_uid = c.account_uid
    AND l.track_id = CAST(json_extract(card.value, '$.id') AS TEXT)
    AND l.is_liked = 1;

CREATE TABLE collection_credits (
    track_id TEXT PRIMARY KEY,
    label TEXT,
    retry_at_ns INTEGER NOT NULL
) STRICT;
