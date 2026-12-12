package threadindex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/core/testdata/storagefixture"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}
func privateDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	check(t, os.Chmod(d, 0700))
	return d
}
func fixture(t *testing.T) string {
	t.Helper()
	return storagefixture.Threads(t, "../../core/testdata")
}
func engine(t *testing.T, ctx context.Context, dir string, feeds ...*core.CommitFeed) *core.Engine {
	t.Helper()
	e, err := activefixture.New(t, ctx, core.Config{Directory: dir, Commits: feeds})
	check(t, err)
	t.Cleanup(func() { check(t, e.Close()) })
	return e
}
func index(t *testing.T, ctx context.Context, path string) *store.Index {
	t.Helper()
	i, err := store.OpenIndex(ctx, path)
	check(t, err)
	t.Cleanup(func() { check(t, i.Close()) })
	return i
}
func operator(t *testing.T) control.Principal {
	t.Helper()
	dir := privateDir(t)
	check(t, control.Initialize(dir))
	s, err := control.Open(dir)
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	token, err := control.ReadOperatorToken(dir)
	check(t, err)
	who, err := s.Authenticate(token)
	check(t, err)
	return who
}

func TestJournalReaderParity(t *testing.T) {
	if _, n := journalParity(t, fixture(t), "", storagefixture.Workspace, "/work/other", "/work/empty"); n != 4 {
		t.Fatalf("indexed %d fixture threads, want 4", n)
	}
}

func TestJournalReaderParityWithParts(t *testing.T) {
	idx, n := journalParity(t, partsFixture(t), "", "/work/parts")
	items, err := idx.Items(testContext(t), "lead")
	check(t, err)
	parts := slices.DeleteFunc(items, func(i store.Item) bool { return i.Kind != string(p.ItemPart) })
	if n != 1 || len(parts) != 2 || parts[0].ItemID != "lead:2" || parts[1].ItemID != "lead:3" {
		t.Fatalf("threads %d, parts %+v", n, parts)
	}
}

func partsFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	lead := core.Run{ID: "lead", SessionID: "parts", SessionIndex: 1, State: core.Running, CreatedAt: at,
		Request: core.Request{RequestID: "lead", Workspace: "/work/parts", Loop: core.LoopRequest{Version: 1}}}
	child := func(id string, state core.State) *core.TaskResult {
		return &core.TaskResult{Output: "found " + id, Run: core.Run{ID: core.RunID(id), SessionID: "parts", State: state, CreatedAt: at,
			ParentRunID: "lead", RootRunID: "lead", Depth: 1, TaskRequest: &core.TaskRequest{RequestID: id, Prompt: "look", Line: "Check " + id}}}
	}
	ended := lead
	ended.State = core.Completed
	events := []core.Event{{Kind: "state", Run: &lead}, {Kind: "task_spawned", TaskResult: child("menu", core.Running)},
		{Kind: "task_spawned", TaskResult: child("form", core.Running)}, {Kind: "task_result", TaskResult: child("menu", core.Completed)},
		{Kind: "task_result", TaskResult: child("form", core.Failed)}, {Kind: "state", Run: &ended}}
	var b bytes.Buffer
	for k := range events {
		e := &events[k]
		e.Sequence, e.RunID, e.Time = uint64(k+1), "lead", at.Add(time.Duration(k)*time.Second)
		if e.Run != nil {
			run := *e.Run
			run.Sequence, run.UpdatedAt = e.Sequence, e.Time
			e.Run = &run
		}
		line, err := json.Marshal(e)
		check(t, err)
		b.Write(append(line, '\n'))
	}
	check(t, os.MkdirAll(filepath.Join(dir, "runs"), 0700))
	check(t, os.WriteFile(filepath.Join(dir, "runs", "lead.jsonl"), b.Bytes(), 0600))
	return dir
}

func journalParity(t *testing.T, dir string, workspaces ...string) (*store.Index, int) {
	t.Helper()
	ctx := testContext(t)
	e := engine(t, ctx, dir)
	idx := index(t, ctx, filepath.Join(privateDir(t), "index.sqlite"))
	check(t, New(e, idx).Sync(ctx))
	service := service.NewThreads(e, present.English)
	who := operator(t)
	first := -1
	for _, ws := range workspaces {
		query := p.ThreadListParams{Workspace: ws, Limit: 1}
		iq := store.ThreadQuery{Workspace: ws, Limit: 1}
		var n int
		for {
			page, err := service.List(ctx, who, query)
			check(t, err)
			rows, err := idx.Threads(ctx, iq)
			check(t, err)
			if len(rows) != len(page.Threads) {
				t.Fatalf("workspace %q page %d: %v vs %+v", ws, n, rows, page)
			}
			if len(rows) == 0 {
				break
			}
			r, want := rows[0], page.Threads[0]
			if r.ThreadID != string(want.ID) || r.Workspace != want.Workspace || r.TurnCount != int64(want.Turns) || r.Title != want.Title || r.CreatedNS != want.CreatedAt.UnixNano() || r.UpdatedNS != want.UpdatedAt.UnixNano() {
				t.Fatalf("index %+v, service %+v", r, want)
			}
			cut, err := service.Cut(ctx, who, want.ID)
			check(t, err)
			history, err := service.Read(ctx, who, p.ThreadReadParams{Thread: want.ID}, cut)
			check(t, err)
			turns, err := idx.Turns(ctx, r.ThreadID)
			check(t, err)
			var local int
			for k, cr := range cut.Runs {
				h := history.Turns[len(history.Turns)-1-k]
				items, err := idx.Items(ctx, string(cr.ID))
				check(t, err)
				if cr.SessionID != core.SessionID(r.ThreadID) {
					if r.ForkRun != string(cr.ID) || r.ForkSeq != int64(cr.Sequence) || r.ParentThread != string(cr.SessionID) {
						t.Fatalf("fork %+v vs source %+v", r, cr)
					}
					items = slices.DeleteFunc(items, func(i store.Item) bool {
						_, seq, ok := strings.Cut(i.ItemID, ":")
						var number uint64
						if !ok || json.Unmarshal([]byte(seq), &number) != nil {
							t.Fatalf("invalid item ID %q", i.ItemID)
						}
						return number > cr.Sequence
					})
				} else {
					if local >= len(turns) {
						t.Fatalf("missing local turn in %v", turns)
					}
					turn := turns[local]
					local++
					if turn.RunID != string(h.ID) || turn.ThreadID != string(h.Thread) || turn.SessionIndex != int64(cr.SessionIndex) || turn.Through != int64(cr.Sequence) ||
						turn.State != string(cr.State) || turn.CreatedNS != cr.CreatedAt.UnixNano() || turn.UpdatedNS != cr.UpdatedAt.UnixNano() {
						t.Fatalf("turn %+v vs run %+v", turn, cr)
					}
				}
				if len(items) != len(h.Items) {
					t.Fatalf("%s: %d indexed items vs %d in history", cr.ID, len(items), len(h.Items))
				}
				for j, it := range items {
					if it.Ordinal != int64(j) || it.ItemID != string(h.Items[j].ID) || it.Kind != string(h.Items[j].Kind) {
						t.Fatalf("item %+v vs %+v", it, h.Items[j])
					}
				}
			}
			if local != len(turns) {
				t.Fatalf("extra local turns %v", turns)
			}
			labels, err := e.SessionLabels(r.Workspace)
			check(t, err)
			k := slices.IndexFunc(labels, func(l core.SessionLabel) bool { return string(l.SessionID) == r.ThreadID })
			if k < 0 || r.LabelRev != int64(labels[k].Revision) || r.RootRun != string(labels[k].RootRunID) {
				t.Fatalf("labels %+v vs thread %+v", labels, r)
			}
			n++
			iq.After = &store.Cursor{CreatedNS: r.CreatedNS, ThreadID: r.ThreadID}
			query.Cursor = page.Next
			if query.Cursor == "" {
				tail, err := idx.Threads(ctx, iq)
				check(t, err)
				if len(tail) != 0 {
					t.Fatalf("extra page: %v", tail)
				}
				break
			}
			if n > 4 {
				t.Fatal("cursor did not advance")
			}
		}
		if first < 0 {
			first = n
		}
	}
	return idx, first
}

func contents(t *testing.T, ctx context.Context, i *store.Index) []byte {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	threads, err := i.Threads(ctx, store.ThreadQuery{Limit: 100})
	check(t, err)
	check(t, enc.Encode(threads))
	for _, th := range threads {
		turns, err := i.Turns(ctx, th.ThreadID)
		check(t, err)
		check(t, enc.Encode(turns))
	}
	cuts, err := i.Cuts(ctx)
	check(t, err)
	check(t, enc.Encode(cuts))
	for _, cut := range cuts {
		items, err := i.Items(ctx, cut.RunID)
		check(t, err)
		check(t, enc.Encode(items))
		state, err := i.Projection(ctx, cut.RunID)
		check(t, err)
		check(t, enc.Encode(state))
		check(t, i.ReadSearch(ctx, func(reader store.SearchReader) error {
			scans, err := reader.Newest(ctx, cut.RunID, int(cut.Through))
			if err != nil {
				return err
			}
			check(t, enc.Encode(scans))
			docs, err := reader.Candidates(ctx, cut.RunID, 1, cut.Through, nil, []string{""})
			if err != nil {
				return err
			}
			slices.SortFunc(docs, func(a, b store.Doc) int { return cmp.Compare(a.Seq, b.Seq) })
			return enc.Encode(docs)
		}))
	}
	return b.Bytes()
}
