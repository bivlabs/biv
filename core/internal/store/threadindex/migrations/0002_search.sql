CREATE TABLE event_scan (
  run_id TEXT NOT NULL, seq INTEGER NOT NULL, at_ns INTEGER NOT NULL,
  role TEXT NOT NULL, kind_eligible INTEGER NOT NULL, content_bytes INTEGER NOT NULL,
  PRIMARY KEY(run_id, seq)
) STRICT;
CREATE TABLE search_doc (
  run_id TEXT NOT NULL, seq INTEGER NOT NULL, content TEXT NOT NULL,
  folded TEXT NOT NULL, raw_sha256 TEXT NOT NULL, PRIMARY KEY(run_id, seq),
  FOREIGN KEY(run_id, seq) REFERENCES event_scan(run_id, seq) ON DELETE CASCADE
) STRICT;
