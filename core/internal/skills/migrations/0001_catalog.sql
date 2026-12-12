-- The callback contract replaces one complete document at a time. Keep the
-- marker independent of both documents; only the folders document is optional.
CREATE TABLE skills_catalog (
    name TEXT PRIMARY KEY NOT NULL CHECK (name IN ('marker', 'state', 'folders')),
    body TEXT NOT NULL
) STRICT;

INSERT INTO skills_catalog (name, body) VALUES
    ('marker', 'skills-catalog-v1' || char(10)),
    ('state', '{"version":1,"workspaces":{}}');
