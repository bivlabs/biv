CREATE TABLE user_language (
    id INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    language TEXT NOT NULL CHECK (language IN ('ko', 'en'))
) STRICT;
