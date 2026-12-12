-- The effort the person asked for in words: for one conversation, or from now
-- on. An intent names a level of the model that runs (highest, lowest), a
-- provider effort identifier, or default; it never names a model, so each
-- turn resolves it against the route it runs on.
CREATE TABLE conversation_effort (
    thread TEXT NOT NULL PRIMARY KEY,
    intent TEXT NOT NULL
) STRICT;
CREATE TABLE default_effort (
    id INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    intent TEXT NOT NULL CHECK (intent <> 'default')
) STRICT;
