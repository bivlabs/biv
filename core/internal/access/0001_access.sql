CREATE TABLE access_state (
    version INTEGER PRIMARY KEY CHECK(version = 1),
    generation INTEGER NOT NULL CHECK(generation >= 0)
) STRICT;
INSERT INTO access_state VALUES (1, 0);

CREATE TABLE access_route (
 route TEXT PRIMARY KEY, provider TEXT NOT NULL, mode TEXT NOT NULL, configured INTEGER NOT NULL CHECK(configured IN (0,1)),
 binding_id TEXT NOT NULL, revision TEXT NOT NULL, auth_state TEXT NOT NULL, expires_at TEXT, last_verified_at TEXT,
 pending INTEGER NOT NULL CHECK(pending IN (0,1)), managed INTEGER NOT NULL CHECK(managed IN (0,1))
) STRICT;
CREATE TABLE access_request (
 request_id TEXT PRIMARY KEY, route TEXT NOT NULL REFERENCES access_route(route) ON DELETE CASCADE, fingerprint TEXT NOT NULL
) STRICT;
CREATE TABLE access_receipt (
 request_id TEXT PRIMARY KEY REFERENCES access_request(request_id) ON DELETE CASCADE,
 operation TEXT NOT NULL, binding_id TEXT NOT NULL, revision TEXT NOT NULL, expires_at TEXT, last_verified_at TEXT
) STRICT;

-- Raw edits by another writer invalidate a previously loaded generation too.
CREATE TRIGGER access_route_insert AFTER INSERT ON access_route
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_route_update AFTER UPDATE ON access_route
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_route_delete AFTER DELETE ON access_route
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_request_insert AFTER INSERT ON access_request
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_request_update AFTER UPDATE ON access_request
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_request_delete AFTER DELETE ON access_request
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_receipt_insert AFTER INSERT ON access_receipt
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_receipt_update AFTER UPDATE ON access_receipt
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
CREATE TRIGGER access_receipt_delete AFTER DELETE ON access_receipt
BEGIN UPDATE access_state SET generation = generation + 1 WHERE version = 1; END;
