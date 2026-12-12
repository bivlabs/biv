package threadindex

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
	p "github.com/bivlabs/biv/core/protocol"
)

const saidWorkspace = "/work/said"

type saidReaders struct {
	e      *core.Engine
	index  *Reader
	served int
}

func saidStart(t *testing.T) *saidReaders {
	t.Helper()
	ctx := testContext(t)
	e := engine(t, ctx, saidfixture.Write(t, saidWorkspace))
	r := &saidReaders{e: e, index: NewReader(index(t, ctx, filepath.Join(privateDir(t), "index.sqlite")), nil)}
	r.sync(t)
	return r
}

func (r *saidReaders) sync(t *testing.T) {
	t.Helper()
	check(t, r.index.Indexer(r.e).Sync(testContext(t)))
}

func (r *saidReaders) recall(ctx context.Context, q string, n int, before time.Time, runs []core.Run, forgot func(string, uint64) bool) (core.ConversationSearch, bool) {
	out, ok := r.index.Search(ctx, q, n, before, runs, forgot)
	if ok {
		r.served++
	}
	return out, ok
}

func (r *saidReaders) search(t *testing.T, q p.ThreadSearchParams) p.ThreadSearchResult {
	t.Helper()
	ctx, who := testContext(t), operator(t)
	journal := service.NewThreads(r.e, present.English)
	indexed := service.NewThreads(r.e, present.English)
	indexed.Recall = r.recall
	served := r.served
	fromJournal, err := service.ThreadSearch{Threads: journal}.Search(ctx, who, q)
	check(t, err)
	fromIndex, err := service.ThreadSearch{Threads: indexed}.Search(ctx, who, q)
	check(t, err)
	if r.served != served+1 || !reflect.DeepEqual(fromJournal, fromIndex) {
		t.Fatalf("%+v: index answered %d times; journal %+v, index %+v", q, r.served-served, fromJournal, fromIndex)
	}
	return fromJournal
}

func saidThreads(result p.ThreadSearchResult) []p.ThreadID {
	var threads []p.ThreadID
	for _, m := range result.Matches {
		threads = append(threads, m.Thread)
	}
	return threads
}

func TestThreadSearchFindsOnlyWhatWasSaid(t *testing.T) {
	r := saidStart(t)
	found := r.search(t, p.ThreadSearchParams{Query: saidfixture.Word})
	if !found.Complete || !slices.Equal(saidThreads(found), []p.ThreadID{saidfixture.Said}) ||
		found.Matches[0].Turn != saidfixture.Said || found.Matches[0].Role != "user" && found.Matches[0].Role != "assistant" {
		t.Fatalf("found %+v", found)
	}
	if helper := r.search(t, p.ThreadSearchParams{Query: "helper words"}); len(helper.Matches) != 0 {
		t.Fatalf("a helper's run was listed: %+v", helper)
	}
	if other := r.search(t, p.ThreadSearchParams{Query: saidfixture.Word, Workspace: "/work/other"}); len(other.Matches) != 0 {
		t.Fatalf("another folder: %+v", other)
	}
	receipts := r.search(t, p.ThreadSearchParams{Query: saidfixture.Receipt})
	threads := saidThreads(receipts)
	slices.Sort(threads)
	if len(threads) != saidfixture.Receipts || len(slices.Compact(threads)) != saidfixture.Receipts {
		t.Fatalf("one row per conversation: %v", saidThreads(receipts))
	}
	if few := r.search(t, p.ThreadSearchParams{Query: saidfixture.Receipt, Limit: 2}); !slices.Equal(saidThreads(few), saidThreads(receipts)[:2]) {
		t.Fatalf("limit 2: %v", saidThreads(few))
	}
}

func TestSearchParityLeavesOutEngineText(t *testing.T) {
	r := saidStart(t)
	everyRun := func(core.Run) bool { return true }
	ctx := testContext(t)
	fromJournal, err := core.SearchRuns(ctx, r.e, saidfixture.Word, 20, everyRun, nil)
	check(t, err)
	fromIndex, err := core.SearchRuns(ctx, r.e, saidfixture.Word, 20, everyRun, r.recall)
	check(t, err)
	var got []string
	for _, m := range fromJournal.Matches {
		got = append(got, string(m.RunID)+":"+string(m.Role))
	}
	slices.Sort(got)
	if r.served != 1 || !reflect.DeepEqual(fromJournal, fromIndex) || !slices.Equal(got, []string{"helper:user", "said:assistant", "said:user"}) {
		t.Fatalf("index answered %d; journal %v; index %+v", r.served, got, fromIndex)
	}
}

func TestThreadSearchNeverFindsForgottenOrErasedWords(t *testing.T) {
	for _, step := range []string{"forgotten", "erased"} {
		t.Run(step, func(t *testing.T) {
			r := saidStart(t)
			q := p.ThreadSearchParams{Query: saidfixture.Erased}
			if before := r.search(t, q); !slices.Equal(saidThreads(before), []p.ThreadID{saidfixture.Said}) {
				t.Fatalf("before: %+v", before)
			}
			if step == "forgotten" {
				saidfixture.Forget(t, r.e, saidWorkspace)
			} else {
				saidfixture.Erase(t, r.e, saidWorkspace)
				r.sync(t)
			}
			if after := r.search(t, q); len(after.Matches) != 0 {
				t.Fatalf("after: %+v", after)
			}
		})
	}
}
