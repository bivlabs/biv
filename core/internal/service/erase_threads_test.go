package service_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestEraseLeavesThreadReadersAtOnce(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e, err := activefixture.New(t, t.Context(), core.Config{Directory: saidfixture.Write(t, ws)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	saidfixture.Erase(t, e, ws)
	who, threads := saidfixture.Owner(t), service.NewThreads(e, present.English)
	list, err := threads.List(t.Context(), who, p.ThreadListParams{Workspace: ws, Limit: 100})
	if err != nil || len(list.Threads) == 0 {
		t.Fatalf("list after erasure: %+v %v", list, err)
	}
	found, err := service.ThreadSearch{Threads: threads}.Search(t.Context(), who, p.ThreadSearchParams{Workspace: ws, Query: saidfixture.Word})
	if err != nil || len(found.Matches) == 0 {
		t.Fatalf("search after erasure: %+v %v", found, err)
	}
	cut, err := threads.Cut(t.Context(), who, saidfixture.Said)
	if err != nil {
		t.Fatal(err)
	}
	read, err := threads.Read(t.Context(), who, p.ThreadReadParams{Thread: saidfixture.Said, Limit: 10}, cut)
	if err != nil || len(read.Turns) == 0 {
		t.Fatalf("read after erasure: %+v %v", read, err)
	}
	for reader, value := range map[string]any{"thread/list": list, "thread/search": found, "thread/read": read} {
		data, err := json.Marshal(value)
		if err != nil || bytes.Contains(data, []byte(saidfixture.Erased)) {
			t.Fatalf("%s still holds the erased word: %s %v", reader, data, err)
		}
	}
}
