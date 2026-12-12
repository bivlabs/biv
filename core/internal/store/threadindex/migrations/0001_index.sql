CREATE TABLE source_cut (
  run_id TEXT PRIMARY KEY, through INTEGER NOT NULL, byte_end INTEGER NOT NULL,
  prefix_sha256 BLOB NOT NULL, projector_version INTEGER NOT NULL
) STRICT;
CREATE TABLE threads (
  thread_id TEXT PRIMARY KEY, workspace TEXT NOT NULL, created_ns INTEGER NOT NULL,
  updated_ns INTEGER NOT NULL, root_run TEXT NOT NULL, title TEXT NOT NULL,
  label_rev INTEGER NOT NULL, turn_count INTEGER NOT NULL, parent_thread TEXT NOT NULL,
  fork_run TEXT NOT NULL, fork_seq INTEGER NOT NULL
) STRICT;
CREATE INDEX threads_workspace_page ON threads(workspace, created_ns DESC, thread_id DESC);
CREATE INDEX threads_page ON threads(created_ns DESC, thread_id DESC);
CREATE TABLE turns (
  run_id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, session_index INTEGER NOT NULL,
  workspace TEXT NOT NULL, parent_run TEXT NOT NULL, created_ns INTEGER NOT NULL,
  updated_ns INTEGER NOT NULL, state TEXT NOT NULL, through INTEGER NOT NULL
) STRICT;
CREATE INDEX turns_thread ON turns(thread_id, session_index, run_id);
CREATE TABLE items (
  run_id TEXT NOT NULL, item_id TEXT NOT NULL, ordinal INTEGER NOT NULL, kind TEXT NOT NULL,
  PRIMARY KEY(run_id, item_id)
) STRICT;
CREATE INDEX items_order ON items(run_id, ordinal);

-- Inputs that cannot be recovered from a group maximum or an item's ID alone.
-- This checkpoint contains no message text, tool arguments, or item output.
CREATE TABLE run_projection (
  run_id TEXT PRIMARY KEY REFERENCES turns(run_id) ON DELETE CASCADE,
  top_level INTEGER NOT NULL, thread_created_ns INTEGER NOT NULL,
  title TEXT NOT NULL, label_rev INTEGER NOT NULL, label_ns INTEGER NOT NULL,
  fork_run TEXT NOT NULL, fork_seq INTEGER NOT NULL, continuation BLOB NOT NULL
) STRICT;
