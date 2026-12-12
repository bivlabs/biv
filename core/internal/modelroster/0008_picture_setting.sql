CREATE TABLE user_picture_setting (
    id INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    keep_local INTEGER NOT NULL CHECK (keep_local IN (0, 1))
) STRICT;
