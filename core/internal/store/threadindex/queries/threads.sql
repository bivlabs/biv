-- name: DeleteThread :exec
DELETE FROM threads WHERE thread_id = ?;
-- name: AggregateThread :exec
INSERT INTO threads (thread_id,workspace,created_ns,updated_ns,root_run,title,label_rev,
                     turn_count,parent_thread,fork_run,fork_seq,last_state)
SELECT t.thread_id,t.workspace,r.thread_created_ns,
       max(max(t.updated_ns) OVER (), CASE WHEN r.label_rev > 0 THEN r.label_ns ELSE t.updated_ns END),
       t.run_id,r.title,r.label_rev,count(*) OVER (),
       coalesce(parent.thread_id,''),r.fork_run,r.fork_seq,
       first_value(coalesce(json_extract(CAST(r.continuation AS TEXT),'$.items.state'),''))
           OVER (ORDER BY t.session_index DESC,t.run_id DESC)
FROM turns t JOIN run_projection r ON r.run_id=t.run_id
LEFT JOIN turns parent ON parent.run_id=r.fork_run
WHERE t.thread_id = ? AND r.top_level = 1
ORDER BY t.session_index,t.run_id LIMIT 1;
-- name: UpdateForks :exec
UPDATE threads SET parent_thread=coalesce((SELECT t.thread_id FROM turns t WHERE t.run_id=threads.fork_run),'')
WHERE fork_run = ?;
-- name: Threads :many
SELECT * FROM threads
WHERE (created_ns,thread_id) < (CAST(sqlc.arg(created) AS INTEGER), CAST(sqlc.arg(id) AS TEXT))
ORDER BY created_ns DESC,thread_id DESC LIMIT CAST(sqlc.arg(page_size) AS INTEGER);
-- name: ThreadsFirst :many
SELECT * FROM threads ORDER BY created_ns DESC,thread_id DESC LIMIT ?;
-- name: WorkspaceThreads :many
SELECT * FROM threads WHERE workspace = sqlc.arg(workspace) AND
(created_ns,thread_id) < (CAST(sqlc.arg(created) AS INTEGER), CAST(sqlc.arg(id) AS TEXT))
ORDER BY created_ns DESC,thread_id DESC LIMIT CAST(sqlc.arg(page_size) AS INTEGER);
-- name: WorkspaceThreadsFirst :many
SELECT * FROM threads WHERE workspace = ? ORDER BY created_ns DESC,thread_id DESC LIMIT ?;
