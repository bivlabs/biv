package threadindex

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
	"github.com/bivlabs/biv/core/internal/testdata/titlefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func titleReaders(t *testing.T, e *core.Engine, idx *store.Index) (summary, indexed map[string]string) {
	t.Helper()
	ctx := testContext(t)
	check(t, New(e, idx).Sync(ctx))
	page, err := service.NewThreads(e, present.English).List(ctx, operator(t), p.ThreadListParams{Workspace: titlefixture.Workspace})
	check(t, err)
	rows, err := idx.Threads(ctx, store.ThreadQuery{Workspace: titlefixture.Workspace, Limit: 100})
	check(t, err)
	summary, indexed = map[string]string{}, map[string]string{}
	for _, thread := range page.Threads {
		summary[string(thread.ID)] = thread.Title
	}
	for _, row := range rows {
		indexed[row.ThreadID] = row.Title
	}
	return summary, indexed
}

func TestTitleFromFirstRequest(t *testing.T) {
	ctx := testContext(t)
	e := engine(t, ctx, titlefixture.Write(t))
	resumed := index(t, ctx, filepath.Join(privateDir(t), "index.sqlite"))
	unlabelled := map[string]string{"loop": "Plan the garden beds", "labelled": "Pick a colour", "cleared": "Clear the label",
		"plain": "", "erased": "remembered garden plan"}
	if summary, indexed := titleReaders(t, e, resumed); !maps.Equal(summary, unlabelled) || !maps.Equal(indexed, unlabelled) {
		t.Fatalf("summary %v, index %v, want %v", summary, indexed, unlabelled)
	}
	titlefixture.Label(t, e)
	labelled := maps.Clone(unlabelled)
	labelled["labelled"] = "Kept label"
	fresh := index(t, ctx, filepath.Join(privateDir(t), "index.sqlite"))
	for _, idx := range []*store.Index{resumed, fresh} {
		if summary, indexed := titleReaders(t, e, idx); !maps.Equal(summary, labelled) || !maps.Equal(indexed, labelled) {
			t.Fatalf("summary %v, index %v, want %v", summary, indexed, labelled)
		}
	}
}

func TestTitleNeverShowsErasedWords(t *testing.T) {
	ctx := testContext(t)
	e := engine(t, ctx, titlefixture.Write(t))
	idx := index(t, ctx, filepath.Join(privateDir(t), "index.sqlite"))
	if summary, indexed := titleReaders(t, e, idx); !strings.Contains(summary["erased"], titlefixture.Erased) || indexed["erased"] != summary["erased"] {
		t.Fatalf("before erasure: summary %q, index %q", summary["erased"], indexed["erased"])
	}
	before := utf8.RuneCountInString("remembered garden plan")
	titlefixture.Erase(t, e)
	summary, indexed := titleReaders(t, e, idx)
	if title := summary["erased"]; strings.Contains(title, titlefixture.Erased) || utf8.RuneCountInString(title) != before || indexed["erased"] != title {
		t.Fatalf("after erasure: summary %q, index %q", title, indexed["erased"])
	}
}
