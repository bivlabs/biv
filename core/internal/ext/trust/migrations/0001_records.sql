CREATE TABLE ext_trust_records (
    kind TEXT NOT NULL CHECK (kind IN ('hook', 'plugin', 'mcp_server', 'project')),
    origin TEXT NOT NULL CHECK (origin IN ('user', 'plugin', 'project')),
    subject_id TEXT NOT NULL CHECK (length(subject_id) > 0),
    fingerprint TEXT NOT NULL CHECK (length(fingerprint) = 64 AND fingerprint NOT GLOB '*[^0-9a-f]*'),
    decision TEXT NOT NULL CHECK (decision IN ('allowed', 'declined', 'undecided')),
    created_ns INTEGER NOT NULL,
    updated_ns INTEGER NOT NULL,
    PRIMARY KEY (kind, origin, subject_id)
) STRICT;
