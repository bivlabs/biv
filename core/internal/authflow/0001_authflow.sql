CREATE TABLE authflow_state (
    version INTEGER PRIMARY KEY CHECK(version = 1),
    generation INTEGER NOT NULL CHECK(generation >= 0)
) STRICT;
INSERT INTO authflow_state VALUES (1, 0);

CREATE TABLE authflow_login (
 login_id TEXT PRIMARY KEY, client_id TEXT NOT NULL, request_id TEXT NOT NULL, provider TEXT NOT NULL,
 expected_revision TEXT NOT NULL, expires_at TEXT NOT NULL, sequence INTEGER NOT NULL CHECK(sequence BETWEEN 1 AND 5),
 UNIQUE(client_id, request_id)
) STRICT;
CREATE TABLE authflow_event (
 login_id TEXT NOT NULL REFERENCES authflow_login(login_id) ON DELETE CASCADE,
 sequence INTEGER NOT NULL CHECK(sequence BETWEEN 1 AND 5), state TEXT NOT NULL, sanitized_error TEXT NOT NULL,
 binding_id TEXT, credential_expires_at TEXT, PRIMARY KEY(login_id,sequence),
 CHECK((state='completed') = (binding_id IS NOT NULL)), CHECK(binding_id IS NOT NULL OR credential_expires_at IS NULL)
) STRICT;

-- Raw edits by another writer invalidate a previously loaded generation too.
CREATE TRIGGER authflow_login_insert AFTER INSERT ON authflow_login
BEGIN UPDATE authflow_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER authflow_login_update AFTER UPDATE ON authflow_login
BEGIN UPDATE authflow_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER authflow_login_delete AFTER DELETE ON authflow_login
BEGIN UPDATE authflow_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER authflow_event_insert AFTER INSERT ON authflow_event
BEGIN UPDATE authflow_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER authflow_event_update AFTER UPDATE ON authflow_event
BEGIN UPDATE authflow_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER authflow_event_delete AFTER DELETE ON authflow_event
BEGIN UPDATE authflow_state SET generation = generation + 1 WHERE version = 1; END;
