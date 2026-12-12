CREATE TABLE claudecode_setting (
    id INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    readable INTEGER NOT NULL CHECK (readable IN (0, 1)),
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    executable TEXT NOT NULL
) STRICT;
