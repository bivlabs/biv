-- name: AddScan :exec
INSERT INTO event_scan (run_id,seq,at_ns,role,kind_eligible,content_bytes) VALUES (?,?,?,?,?,?);
-- name: AddDoc :exec
INSERT INTO search_doc (run_id,seq,content,folded,raw_sha256) VALUES (?,?,?,?,?);
-- name: DeleteScans :exec
DELETE FROM event_scan WHERE run_id = ?;
-- name: ScanNewest :many
SELECT * FROM event_scan WHERE run_id = ? ORDER BY seq DESC LIMIT ?;
