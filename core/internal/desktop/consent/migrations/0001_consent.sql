CREATE TABLE consent (
    kind TEXT NOT NULL CHECK (kind IN ('site', 'app')),
    subject TEXT NOT NULL CHECK (length(subject) > 0),
    decision TEXT NOT NULL CHECK (decision IN ('allow', 'deny')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (kind, subject)
) STRICT;
