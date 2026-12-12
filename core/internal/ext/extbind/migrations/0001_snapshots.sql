CREATE TABLE ext_offer_snapshots (
    thread TEXT NOT NULL,
    digest TEXT NOT NULL CHECK(length(digest) = 64),
    tools BLOB NOT NULL,
    PRIMARY KEY(thread,digest)
) STRICT;
