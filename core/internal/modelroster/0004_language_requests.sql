CREATE TABLE language_request (
    request_key TEXT PRIMARY KEY,
    language TEXT NOT NULL CHECK (language IN ('ko', 'en'))
) STRICT;
