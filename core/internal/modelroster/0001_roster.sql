CREATE TABLE roster_initialized (
    version INTEGER NOT NULL PRIMARY KEY CHECK (version = 1)
) STRICT;
CREATE TABLE roster_provider (
    provider TEXT NOT NULL PRIMARY KEY,
    model_count INTEGER NOT NULL CHECK (model_count BETWEEN 0 AND 32)
) STRICT;
CREATE TABLE roster_model (
    provider TEXT NOT NULL REFERENCES roster_provider(provider),
    position INTEGER NOT NULL CHECK (position >= 0),
    model TEXT NOT NULL,
    PRIMARY KEY (provider, position),
    UNIQUE (provider, model)
) STRICT;

-- Seed only in the migration. A receipt must never repair lost state on reopen.
INSERT INTO roster_initialized VALUES (1);
INSERT INTO roster_provider VALUES ('openai', 0), ('anthropic', 0);

CREATE TABLE roster_default (
    id INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    provider TEXT NOT NULL, auth TEXT NOT NULL, model TEXT NOT NULL, effort TEXT NOT NULL
) STRICT;
CREATE TABLE roster_slot (
    position INTEGER NOT NULL PRIMARY KEY CHECK (position >= 0),
    name TEXT NOT NULL UNIQUE,
    provider TEXT NOT NULL, auth TEXT NOT NULL, model TEXT NOT NULL, effort TEXT NOT NULL,
    fallback_provider TEXT NOT NULL, fallback_auth TEXT NOT NULL,
    fallback_model TEXT NOT NULL, fallback_effort TEXT NOT NULL,
    switch_at INTEGER NOT NULL, stop_at INTEGER NOT NULL
) STRICT;
