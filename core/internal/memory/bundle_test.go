package memory_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func bundleEntry(kind, scope, id string, revision uint64, count int) memory.Entry {
	meta := &memory.Metadata{V: memory.TypedVersion, Type: kind, Kind: "explicit", State: "active"}
	if count > 0 {
		meta.Count = &memory.AgreementCount{N: count, Last: time.Unix(1, 0)}
	}
	content := id + " " + strings.Repeat("x", 680)
	return memory.Entry{Key: memory.Key{Scope: scope, ID: id}, Revision: revision, Content: content, Metadata: meta}
}

func TestBundleBudgetsAndOverflow(t *testing.T) {
	var entries []memory.Entry
	for i := range 30 {
		entries = append(entries, bundleEntry("boundary", "user", fmt.Sprintf("boundary-b%02d", i), uint64(100+i), 0))
	}
	for i := range 20 {
		count := 1
		if i == 0 {
			count = 5
		}
		entries = append(entries, bundleEntry("agreement", "user", fmt.Sprintf("agreement-a%02d", i), uint64(200+i), count))
	}
	for i := range 6 {
		entries = append(entries, bundleEntry("intent", "workspace", fmt.Sprintf("intent-i%02d", i), uint64(300+i), 0))
		entries = append(entries, bundleEntry("preference", "user", fmt.Sprintf("preference-p%02d", i), uint64(400+i), 0))
	}
	bundle, err := memory.BuildBundle(entries)
	if err != nil {
		t.Fatal(err)
	}
	budgets := map[string]memory.BundleBudget{}
	for _, budget := range bundle.Budgets {
		budgets[budget.Group] = budget
		if budget.Limit > 0 && budget.Bytes > budget.Limit {
			t.Fatalf("budget exceeded: %+v", budget)
		}
	}
	if b := budgets[memory.BundleBoundaries]; b.Limit != 0 || b.Loaded != 30 || b.LeftOut != 0 {
		t.Fatalf("boundaries were budgeted: %+v", b)
	}
	if a := budgets[memory.BundleAgreements]; a.Limit != 12<<10 || a.LeftOut == 0 || a.Loaded+a.LeftOut != 20 {
		t.Fatalf("agreement budget: %+v", a)
	}
	if p := budgets[memory.BundleIntentsPreferences]; p.Limit != 8<<10 || p.LeftOut == 0 || p.Loaded+p.LeftOut != 12 {
		t.Fatalf("intent and preference budget: %+v", p)
	}
	loaded := map[string]bool{}
	for _, entry := range bundle.Entries {
		loaded[entry.ID] = true
	}
	for i := range 6 {
		if !loaded[fmt.Sprintf("intent-i%02d", i)] {
			t.Fatalf("a preference loaded before intent %d", i)
		}
	}
	if !loaded["agreement-a00"] || loaded["agreement-a01"] || !loaded["agreement-a19"] {
		t.Fatal("agreements were not chosen by count, then newest revision")
	}
	if !loaded["preference-p05"] || loaded["preference-p00"] {
		t.Fatal("preferences were not chosen newest first")
	}
	for _, left := range bundle.Overflow {
		if loaded[left.ID] || left.Reason != "budget" {
			t.Fatalf("overflow is wrong: %+v", left)
		}
	}
	if len(bundle.Overflow) != budgets[memory.BundleAgreements].LeftOut+budgets[memory.BundleIntentsPreferences].LeftOut {
		t.Fatalf("overflow count %d differs from the budgets", len(bundle.Overflow))
	}
}

func TestBundleRenderIsDeterministic(t *testing.T) {
	entries := []memory.Entry{
		bundleEntry("preference", "user", "preference-tables", 9, 0),
		bundleEntry("boundary", "workspace", "boundary-deploy", 8, 0),
		bundleEntry("agreement", "user", "agreement-quiet", 7, 1),
		bundleEntry("intent", "workspace", "intent-scope", 6, 0),
		bundleEntry("boundary", "user", "boundary-photos", 5, 0),
		bundleEntry("agreement", "user", "agreement-json", 4, 3),
	}
	first, err := memory.BuildBundle(entries)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		shuffled := slices.Clone(entries)
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		again, err := memory.BuildBundle(shuffled)
		if err != nil || again.Text != first.Text {
			t.Fatalf("input order changed the bundle: %v", err)
		}
	}
	lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(first.Text, memory.BundleHeader), "\n"), "\n")
	var order []string
	for _, line := range lines {
		var decoded memory.BundleLine
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatal(err)
		}
		order = append(order, decoded.Name)
	}
	want := []string{"agreement-json", "intent-scope", "boundary-photos", "boundary-deploy", "agreement-quiet", "preference-tables"}
	if !slices.Equal(order, want) {
		t.Fatalf("bundle order = %v, want %v", order, want)
	}
	if !strings.HasPrefix(lines[0], `{"type":"agreement","scope":"user","name":"agreement-json","text":`) || !strings.HasSuffix(lines[0], `"basis":"explicit","count":3}`) {
		t.Fatalf("line format changed: %s", lines[0])
	}
	if _, text, err := memory.RenderBundle(nil); err != nil || text != "" {
		t.Fatalf("an empty bundle rendered %q", text)
	}
}
