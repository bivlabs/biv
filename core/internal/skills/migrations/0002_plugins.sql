-- Widen the row-name constraint without re-encoding any legacy document.
ALTER TABLE skills_catalog RENAME TO skills_catalog_v1;
CREATE TABLE skills_catalog (
    name TEXT PRIMARY KEY NOT NULL CHECK (name IN ('marker', 'state', 'folders', 'plugin')),
    body TEXT NOT NULL
) STRICT;
INSERT INTO skills_catalog (name, body) SELECT name, body FROM skills_catalog_v1;
DROP TABLE skills_catalog_v1;
