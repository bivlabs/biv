package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/core/testdata/storagefixture"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func checkIndex(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestServingIndexRecovery(t *testing.T) {
	for _, damage := range []string{"corrupt", "projector"} {
		t.Run(damage, func(t *testing.T) {
			dir := storagefixture.Threads(t, "../core/testdata")
			ctx := t.Context()
			e, err := activefixture.New(t, ctx, core.Config{Directory: dir})
			checkIndex(t, err)
			defer e.Close()
			path := filepath.Join(dir, "index", "index.sqlite")
			checkIndex(t, os.Mkdir(filepath.Dir(path), 0700))
			checkIndex(t, os.WriteFile(path+".bad-100", []byte("previous"), 0600))
			checkIndex(t, os.WriteFile(path+".bad-100-wal", []byte("previous wal"), 0600))
			checkIndex(t, os.WriteFile(path+".bad-unrelated", nil, 0600))
			if damage == "corrupt" {
				checkIndex(t, os.WriteFile(path, bytes.Repeat([]byte("not a database"), 80), 0600))
				for _, s := range []string{"-wal", "-shm"} {
					checkIndex(t, os.WriteFile(path+s, []byte("orphan"+s), 0600))
				}
			} else {
				var log bytes.Buffer
				first := openThreadIndex(ctx, dir, &log)
				checkIndex(t, first.reader.Indexer(e).Sync(ctx))
				first.close()
				db, err := sqlite.Open(ctx, path, sqlite.Options{})
				checkIndex(t, err)
				checkIndex(t, db.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `UPDATE source_cut SET projector_version=0`)
					return err
				}))
				checkIndex(t, db.Close())
			}
			old, err := os.ReadFile(path)
			checkIndex(t, err)
			var log bytes.Buffer
			x := openThreadIndex(ctx, dir, &log)
			defer x.close()
			if x.reader == nil || strings.Count(log.String(), "\n") != 1 || !strings.Contains(log.String(), "rebuilding") {
				t.Fatal(log.String())
			}
			bad, err := filepath.Glob(path + ".bad-[0-9]*")
			checkIndex(t, err)
			wantFiles := 1
			if damage == "corrupt" {
				wantFiles = 3
			}
			if len(bad) != wantFiles {
				t.Fatalf("archives %v", bad)
			}
			archived, err := os.ReadFile(bad[0])
			checkIndex(t, err)
			if !bytes.Equal(archived, old) {
				t.Fatal("archived database changed")
			}
			if damage == "corrupt" {
				for _, s := range []string{"-wal", "-shm"} {
					b, err := os.ReadFile(bad[0] + s)
					checkIndex(t, err)
					if string(b) != "orphan"+s {
						t.Fatal("boot changed quarantined sidecar", s)
					}
				}
			}
			_, err = os.Stat(path + ".bad-unrelated")
			checkIndex(t, err)
			query := core.ConversationQuery{Workspace: "/work/other", Query: "foreign-only"}
			all := func(core.Run) bool { return true }
			want, err := e.SearchConversations(ctx, query, all)
			checkIndex(t, err)
			for _, ready := range []bool{false, true} {
				if ready {
					checkIndex(t, x.reader.Indexer(e).Sync(ctx))
				}
				if x.reader.CaughtUp(ctx, e.List()) != ready {
					t.Fatalf("readiness before/after rebuild: want %v", ready)
				}
				got, err := core.SearchConversations(ctx, e, query, all, x.reader.Search)
				checkIndex(t, err)
				a, err := json.Marshal(got)
				checkIndex(t, err)
				b, err := json.Marshal(want)
				checkIndex(t, err)
				if !bytes.Equal(a, b) {
					t.Fatalf("ready=%t: %s vs %s", ready, a, b)
				}
			}
		})
	}
}

func TestArchiveIndexSidecars(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.sqlite")
	for _, s := range []string{"", "-wal", "-shm"} {
		checkIndex(t, os.WriteFile(path+s, []byte("old"+s), 0600))
	}
	checkIndex(t, archiveIndex(path))
	entries, err := filepath.Glob(path + ".bad-*")
	checkIndex(t, err)
	if len(entries) != 3 {
		t.Fatal(entries)
	}
	base := entries[0]
	for _, s := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(base + s)
		checkIndex(t, err)
		if string(b) != "old"+s {
			t.Fatal("lost sidecar", s)
		}
	}
}
