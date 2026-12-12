-- name: Cut :one
SELECT * FROM source_cut WHERE run_id = ?;
-- name: Cuts :many
SELECT * FROM source_cut ORDER BY run_id;
-- name: PutCut :exec
INSERT OR REPLACE INTO source_cut (run_id,through,byte_end,prefix_sha256,projector_version) VALUES (?, ?, ?, ?, ?);
-- name: DeleteCut :exec
DELETE FROM source_cut WHERE run_id = ?;
-- name: RunThread :one
SELECT thread_id FROM turns WHERE run_id = ?;
-- name: PutTurn :exec
INSERT INTO turns (run_id,thread_id,session_index,workspace,parent_run,created_ns,updated_ns,state,through)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(run_id) DO UPDATE SET thread_id=excluded.thread_id, session_index=excluded.session_index,
workspace=excluded.workspace, parent_run=excluded.parent_run, created_ns=excluded.created_ns,
updated_ns=excluded.updated_ns, state=excluded.state, through=excluded.through;
-- name: DeleteTurn :exec
DELETE FROM turns WHERE run_id = ?;
-- name: PutProjection :exec
INSERT OR REPLACE INTO run_projection (run_id,top_level,thread_created_ns,title,label_rev,label_ns,fork_run,fork_seq,continuation)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);
-- name: Projection :one
SELECT * FROM run_projection WHERE run_id = ?;
-- name: Turns :many
SELECT t.* FROM turns t JOIN run_projection r USING (run_id)
WHERE t.thread_id = ? AND r.top_level = 1 ORDER BY t.session_index, t.run_id;
-- name: Items :many
SELECT * FROM items WHERE run_id = ? ORDER BY ordinal;
-- name: CountItems :one
SELECT COUNT(*) FROM items WHERE run_id = ?;
-- name: AddItem :exec
INSERT INTO items (run_id,item_id,ordinal,kind) VALUES (?, ?, ?, ?);
-- name: DeleteItems :exec
DELETE FROM items WHERE run_id = ?;
