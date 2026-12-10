ALTER TABLE likes_collectors ADD COLUMN history_enabled INTEGER NOT NULL DEFAULT 0 CHECK (history_enabled IN (0, 1));
ALTER TABLE likes_collectors ADD COLUMN history_error TEXT NOT NULL DEFAULT '';

CREATE INDEX listening_history_days ON listening_history (account_uid, played_on);

CREATE TABLE listening_history_coverage (
    account_uid INTEGER NOT NULL PRIMARY KEY CHECK (account_uid > 0),
    last_nonempty_at_ns INTEGER NOT NULL,
    gap_after TEXT NOT NULL DEFAULT '',
    gap_before TEXT NOT NULL DEFAULT ''
) STRICT;
