-- Decimal text preserves the full unsigned revision range of the file format.
CREATE TABLE drafts_current (
    workspace TEXT NOT NULL,
    session_id TEXT NOT NULL,
    text TEXT NOT NULL,
    images TEXT NOT NULL,
    intent TEXT NOT NULL,
    revision TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    active INTEGER NOT NULL CHECK (active IN (0, 1)),
    PRIMARY KEY (workspace, session_id)
) STRICT;

CREATE INDEX drafts_active ON drafts_current(active) WHERE active = 1;

-- Receipt order is insertion order, independent of wall clock or request ID.
-- No prior text, images or intent are kept here.
CREATE TABLE drafts_receipts (
    sequence INTEGER PRIMARY KEY NOT NULL,
    workspace TEXT NOT NULL,
    session_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    revision TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    digest TEXT NOT NULL,
    UNIQUE (workspace, session_id, request_id),
    FOREIGN KEY (workspace, session_id) REFERENCES drafts_current(workspace, session_id)
) STRICT;

CREATE INDEX drafts_receipt_order ON drafts_receipts(workspace, session_id, sequence);
