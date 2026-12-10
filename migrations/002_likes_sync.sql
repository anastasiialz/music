CREATE TABLE library_catalog (
    account_uid INTEGER NOT NULL PRIMARY KEY CHECK (account_uid > 0),
    data BLOB NOT NULL
) STRICT;

CREATE TABLE likes_collectors (
    account_uid INTEGER NOT NULL PRIMARY KEY CHECK (account_uid > 0),
    credential BLOB,
    error_code TEXT NOT NULL DEFAULT ''
) STRICT;
