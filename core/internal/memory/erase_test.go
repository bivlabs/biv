package memory_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestForgottenRecordsAndMarks(t *testing.T) { memory.WithSQLLog(t, checkForgottenRecordsAndMarks) }

func checkForgottenRecordsAndMarks(t *testing.T, backend *memory.TestLog) {
	ctx := t.Context()
	store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	owner, policy := memory.Origin{Kind: "owner"}, memory.Origin{Kind: "memory_policy", RunID: "R9"}
	fact, err := store.Apply(ctx, typedChange(t, "", "fact-staging-host", "fact", "The staging server is 10.0.3.7.", "10.0.3.7"), policy)
	if err != nil {
		t.Fatal(err)
	}
	notForgotten := fact.Metadata.Clone()
	notForgotten.Forgotten = true
	if _, err := store.Apply(ctx, memory.Change{Key: fact.Key, RequestID: "forget-0", ExpectedRevision: fact.Revision,
		Content: fact.Content, Metadata: notForgotten}, owner); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("a live record was marked forgotten: %v", err)
	}
	if sources, err := store.Forgotten(); err != nil || len(sources) != 0 {
		t.Fatalf("forgotten before any forget: %v %v", sources, err)
	}
	if _, err := store.Apply(ctx, memory.Change{Key: fact.Key, RequestID: "forget-1", ExpectedRevision: fact.Revision,
		Retract: true, Metadata: notForgotten}, owner); err != nil {
		t.Fatal(err)
	}

	source := fact.Metadata.Sources[0]
	source.Sequence, source.Quote, source.Start, source.End = 7, "공유기", 0, 3
	mark := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: "/tmp/source", ID: "forget-0011223344556677"},
		RequestID: "forget-2", Retract: true, Metadata: &memory.Metadata{V: memory.TypedVersion, Type: memory.MarkType,
			UID: "m-cccccccccccccccccccc", Project: "p-aaaaaaaaaaaaaaaa", Kind: "observed", State: "active",
			Reason: "Forgotten at the owner's request", Sources: []memory.Source{source}, Forgotten: true}}
	live := mark
	live.Retract, live.Content = false, "words"
	if _, err := store.Apply(ctx, live, owner); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("a forget mark that is not a tombstone was accepted: %v", err)
	}
	if _, err := store.Apply(ctx, mark, policy); err != nil {
		t.Fatalf("a first mark is its own tombstone: %v", err)
	}
	sources, err := store.Forgotten()
	if err != nil || len(sources) != 2 || !slices.Contains(sources, fact.Metadata.Sources[0]) || !slices.Contains(sources, source) {
		t.Fatalf("forgotten sources: %+v %v", sources, err)
	}
	if !slices.Contains(memory.Types, "fact") || slices.Contains(memory.Types, memory.MarkType) || memory.ValidTypedName(memory.MarkType, mark.ID) {
		t.Fatal("a forget mark became a proposable record type")
	}
}

func TestEraseMasksRevisionsAndKeepsTheLedgerVerifiable(t *testing.T) {
	memory.WithSQLLog(t, checkEraseMasksRevisionsAndKeepsTheLedgerVerifiable)
}

func checkEraseMasksRevisionsAndKeepsTheLedgerVerifiable(t *testing.T, backend *memory.TestLog) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	policy, owner := memory.Origin{Kind: "memory_policy", RunID: "R9"}, memory.Origin{Kind: "owner"}
	if _, err := store.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "release-style"}, RequestID: "plain",
		Content: "Prefer short release summaries."}, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatal(err)
	}
	const content, quote = "The staging server is 10.0.3.7.", "스테이징 서버 주소는 10.0.3.7이야"
	fact, err := store.Apply(ctx, typedChange(t, "", "fact-staging-host", "fact", content, quote), policy)
	if err != nil {
		t.Fatal(err)
	}
	other := typedChange(t, "", "boundary-no-reboot", "boundary", "그 서버는 재부팅하지 마", "그 서버는 재부팅하지 마")
	other.RequestID, other.Metadata.UID, other.Metadata.Sources[0].Sequence = "extract-1", "m-cccccccccccccccccccc", 2
	if _, err := store.Apply(ctx, other, policy); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := backend.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	if store, err = backend.Open(t, path); err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if reopened, err := backend.Read(t, path); err != nil || !bytes.Equal(reopened, before) {
		t.Fatalf("opening an existing ledger rewrote it: %v", err)
	}

	request := memory.EraseRequest{Keys: []memory.Key{fact.Key}, RequestID: "erase-1", Origin: owner}
	erased, err := store.Erase(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(erased) != 1 || !erased[0].Erased || !erased[0].Retracted || erased[0].Revision != 4 || erased[0].Content != "" {
		t.Fatalf("tombstone: %+v", erased)
	}
	after, err := backend.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(after, []byte("10.0.3.7")) {
		t.Fatalf("the erased text is still in the ledger:\n%s", after)
	}
	old, now := bytes.Split(before, []byte("\n")), bytes.Split(after, []byte("\n"))
	if !bytes.Equal(old[0], now[0]) || !bytes.Equal(old[2], now[2]) || bytes.Equal(old[1], now[1]) {
		t.Fatalf("records other than the erased one changed:\n%s\n%s", before, after)
	}
	history, err := store.History(fact.Key)
	if err != nil || len(history) != 2 {
		t.Fatalf("history: %+v %v", history, err)
	}
	digest := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	first := history[0]
	if first.Revision != fact.Revision || first.Origin != policy || !first.Time.Equal(fact.UpdatedAt) ||
		first.Change.Content != memory.Mask(content) || first.Change.Metadata.Sources[0].Quote != memory.Mask(quote) ||
		first.Change.Metadata.Sources[0].SHA256 != fact.Metadata.Sources[0].SHA256 || first.Redacted == nil ||
		first.Redacted.Fields["/change/content"] != digest(content) ||
		first.Redacted.Fields["/change/metadata/sources/0/quote"] != digest(quote) ||
		!slices.Equal(first.Redacted.Erasures, []string{"erase-1"}) {
		t.Fatalf("masked revision: %+v %+v", first, first.Redacted)
	}
	raw, err := json.Marshal(history[1])
	if err != nil || bytes.Contains(raw, []byte(content)) || !history[1].Change.Erase {
		t.Fatalf("the tombstone carries the text or no erase mark: %s %v", raw, err)
	}

	change := typedChange(t, "", "fact-staging-host", "fact", content, quote)
	change.RequestID, change.ExpectedRevision = "extract-9", erased[0].Revision
	if _, err := store.Apply(ctx, change, policy); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("an erased record took a new revision: %v", err)
	}
	again, err := store.Erase(ctx, request)
	if err != nil || len(again) != 1 || again[0].Revision != erased[0].Revision {
		t.Fatalf("a retried erasure did not return its receipt: %+v %v", again, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := backend.Open(t, path)
	if err != nil {
		t.Fatalf("the erased ledger does not replay: %v", err)
	}
	defer reopened.Close()
	if entry, err := reopened.Get(fact.Key); err != nil || !entry.Erased {
		t.Fatalf("reopened tombstone: %+v %v", entry, err)
	}
}
