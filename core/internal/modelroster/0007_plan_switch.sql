-- Whether the person let Biv move work to their other subscription at the
-- plan lines: for one conversation, or from now on. Off until they say so.
CREATE TABLE conversation_plan_switch (
    thread TEXT NOT NULL PRIMARY KEY,
    allowed INTEGER NOT NULL CHECK (allowed IN (0, 1))
) STRICT;
CREATE TABLE default_plan_switch (
    id INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    allowed INTEGER NOT NULL CHECK (allowed IN (0, 1))
) STRICT;
