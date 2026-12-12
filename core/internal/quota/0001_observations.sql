CREATE TABLE quota_status (
    id INTEGER NOT NULL PRIMARY KEY,
    carried INTEGER NOT NULL CHECK (carried IN (0, 1)),
    position INTEGER NOT NULL CHECK (position >= 0),
    provider TEXT NOT NULL,
    auth TEXT NOT NULL,
    binding TEXT NOT NULL,
    observed_at TEXT NOT NULL,
    source TEXT NOT NULL,
    UNIQUE (carried, provider, auth, binding)
) STRICT;
CREATE TABLE quota_window (
    status INTEGER NOT NULL REFERENCES quota_status(id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    name TEXT NOT NULL,
    used_percent REAL NOT NULL,
    minutes INTEGER NOT NULL,
    reset_at TEXT NOT NULL,
    PRIMARY KEY (status, position)
) STRICT;
