package memory_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func presumptionSource(sequence uint64, quote string) memory.Source {
	return memory.Source{Workspace: "/tmp/source", RunID: "R1", Sequence: sequence, SHA256: strings.Repeat("a", 64),
		Quote: quote, Start: 0, End: len([]rune(quote)), Speaker: "owner"}
}

var (
	firstSaid, secondSaid = presumptionSource(1, "표로 보니까 좋네"), presumptionSource(2, "표가 낫다")
	twoSessions           = &memory.Sessions{Of: map[memory.Source]string{firstSaid: "S1", secondSaid: "S2"},
		Times: map[memory.Source]time.Time{firstSaid: time.Unix(2, 0), secondSaid: time.Unix(1, 0)}}
)

func applyPresumption(t *testing.T, store *memory.Store) memory.Entry {
	t.Helper()
	entry, err := store.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: "preference-tables"}, RequestID: "extract-0",
		Content: "The owner prefers tables.", Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference",
			UID: "m-bbbbbbbbbbbbbbbbbbbb", Kind: "inferred", State: "active", Reason: "Seen in two sessions",
			Presumption: &memory.Presumption{Sessions: []string{"S1", "S2"}, ConfirmedIn: "S2"},
			Sources:     []memory.Source{firstSaid, secondSaid}}}, memory.Origin{Kind: "memory_policy", RunID: "R9"})
	if err != nil || !entry.Metadata.Presumed() {
		t.Fatalf("presumption: %+v %v", entry, err)
	}
	return entry
}

func forgetMark(source memory.Source, requestID string, forgotten bool, revision uint64) memory.Change {
	return memory.Change{Key: memory.Key{Scope: "workspace", Workspace: "/tmp/source", ID: "forget-00112233445566" + requestID[len(requestID)-2:]},
		RequestID: requestID, ExpectedRevision: revision, Retract: true, Metadata: &memory.Metadata{V: memory.TypedVersion,
			Type: memory.MarkType, UID: "m-cccccccccccccccccccc", Project: "p-aaaaaaaaaaaaaaaa", Kind: "observed", State: "active",
			Reason: "Forgotten at the owner's request", Sources: []memory.Source{source}, Forgotten: forgotten}}
}

func rendered(t *testing.T, entry memory.Entry) string {
	t.Helper()
	_, text, err := memory.RenderBundle([]memory.Entry{entry})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestCorrectionLimitTracksLiveSources(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	memory.WithSQLLog(t, func(t *testing.T, backend *memory.TestLog) {
		store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		e := applyPresumption(t, store)
		m := e.Metadata.Clone()
		m.Reason, m.Detail = memory.CorrectionLimitReason, e.Content
		_, err = store.Apply(t.Context(), memory.Change{Key: e.Key, ExpectedRevision: e.Revision, RequestID: "learn",
			Metadata: m, Content: firstSaid.Quote}, policyOrigin)
		if err != nil {
			t.Fatal(err)
		}
		who := memory.Origin{Kind: "owner"}
		mark, held, _, err := store.ApplyForget(t.Context(), forgetMark(firstSaid, "forget-01", true, 0), who, twoSessions)
		if err != nil || len(held) != 1 || held[0].Content != secondSaid.Quote || held[0].Metadata.Presumed() {
			t.Errorf("after forget: %+v, %v", held, err)
		}
		_, back, _, err := store.ApplyForget(t.Context(), forgetMark(firstSaid, "lift-01", false, mark.Revision), who, twoSessions)
		if err != nil || len(back) != 1 || back[0].Content != firstSaid.Quote || !back[0].UserSetLimit() {
			t.Fatalf("after restore: %+v, %v", back, err)
		}
		_, err = store.Erase(t.Context(), memory.EraseRequest{Keys: []memory.Key{mark.Key}, RequestID: "erase-01", Origin: who,
			Sessions: twoSessions, Requote: func(s memory.Source) (string, bool) { return memory.Mask(s.Quote), s == firstSaid }})
		if err != nil {
			t.Fatal(err)
		}
		history, err := store.History(e.Key)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range history {
			if r.Change.Metadata.Reason == memory.CorrectionLimitReason && r.Change.Content != secondSaid.Quote {
				t.Errorf("after erasure: revision=%d content=%q", r.Revision, r.Change.Content)
			}
		}
	})
}

func TestPresumptionSettlesOnForgetAndRestore(t *testing.T) {
	memory.WithSQLLog(t, checkPresumptionSettlesOnForgetAndRestore)
}

func checkPresumptionSettlesOnForgetAndRestore(t *testing.T, backend *memory.TestLog) {
	ctx, owner := t.Context(), memory.Origin{Kind: "owner"}
	store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	presumed := applyPresumption(t, store)
	before := rendered(t, presumed)

	mark, settled, _, err := store.ApplyForget(ctx, forgetMark(firstSaid, "forget-01", true, 0), owner, twoSessions)
	if err != nil || len(settled) != 1 || settled[0].Key != presumed.Key || settled[0].Revision != mark.Revision+1 {
		t.Fatalf("forget settled %+v: %v", settled, err)
	}
	held := settled[0].Metadata
	if held.State != "held" || held.Presumed() || !slices.Equal(held.Sources, []memory.Source{secondSaid}) ||
		!slices.Equal(held.SetAside, []memory.Source{firstSaid}) || !slices.Equal(held.Presumption.Sessions, []string{"S2"}) {
		t.Fatalf("held presumption: %+v %+v", held, held.Presumption)
	}
	if again, _, err := store.SettlePresumptions(ctx, "forget-01", owner, twoSessions); err != nil || len(again) != 0 {
		t.Fatalf("settling again: %+v %v", again, err)
	}

	_, settled, _, err = store.ApplyForget(ctx, forgetMark(firstSaid, "lift-01", false, mark.Revision), owner, twoSessions)
	if err != nil || len(settled) != 1 {
		t.Fatalf("lift settled %+v: %v", settled, err)
	}
	back := settled[0]
	if !back.Metadata.Presumed() || back.Metadata.SetAside != nil || !slices.Equal(back.Metadata.Sources, presumed.Metadata.Sources) {
		t.Fatalf("restored presumption: %+v", back.Metadata)
	}
	if after := rendered(t, back); after != before {
		t.Fatalf("restored bundle line differs:\n%s\n%s", before, after)
	}
}

func TestPresumptionEraseScrubsSourcesInPlace(t *testing.T) {
	memory.WithSQLLog(t, checkPresumptionEraseScrubsSourcesInPlace)
}

func checkPresumptionEraseScrubsSourcesInPlace(t *testing.T, backend *memory.TestLog) {
	ctx, owner := t.Context(), memory.Origin{Kind: "owner"}
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	presumed := applyPresumption(t, store)
	erase := func(source memory.Source, requestID string, mask bool) []memory.Entry {
		t.Helper()
		mark, err := store.Apply(ctx, forgetMark(source, requestID, true, 0), owner)
		if err != nil {
			t.Fatal(err)
		}
		erased, err := store.Erase(ctx, memory.EraseRequest{Keys: []memory.Key{mark.Key}, RequestID: "erase-" + requestID, Origin: owner,
			Sessions: twoSessions, Requote: func(other memory.Source) (string, bool) {
				if mask && other == source {
					return memory.Mask(other.Quote), true
				}
				return "", false
			}})
		if err != nil {
			t.Fatal(err)
		}
		return erased
	}

	erase(firstSaid, "mark-01", true)
	entry, err := store.Get(presumed.Key)
	if err != nil || entry.Revision != presumed.Revision || entry.Metadata.State != "held" ||
		!slices.Equal(entry.Metadata.Sources, []memory.Source{secondSaid}) || entry.Metadata.SetAside != nil ||
		!slices.Equal(entry.Metadata.Presumption.Sessions, []string{"S2"}) || entry.Metadata.Presumption.ConfirmedIn != "" {
		t.Fatalf("after the first erasure: %+v %+v %v", entry, entry.Metadata, err)
	}
	history, err := store.History(presumed.Key)
	if err != nil || len(history) != 1 || history[0].Redacted == nil || history[0].Redacted.Fields["/change/metadata/sources/0/quote"] == "" {
		t.Fatalf("history: %+v %v", history, err)
	}
	if raw, err := history[0].MarshalJSON(); err != nil || bytes.Contains(raw, []byte(firstSaid.Quote)) {
		t.Fatalf("the erased words stay in the presumption: %s %v", raw, err)
	}

	erase(secondSaid, "mark-02", false)
	if entry, err = store.Get(presumed.Key); err != nil || entry.Revision != presumed.Revision || entry.Metadata.State != "held" ||
		len(entry.Metadata.Sources) != 0 || len(entry.Metadata.Presumption.Sessions) != 0 || entry.Erased {
		t.Fatalf("after the second erasure: %+v %v", entry, err)
	}
	if history, err = store.History(presumed.Key); err != nil || len(history) != 1 || !slices.Equal(history[0].Redacted.Erasures, []string{"erase-mark-01", "erase-mark-02"}) {
		t.Fatalf("history after the second erasure: %+v %v", history, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := backend.Open(t, path)
	if err != nil {
		t.Fatalf("the scrubbed ledger does not replay: %v", err)
	}
	defer reopened.Close()
	if entry, err := reopened.Get(presumed.Key); err != nil || entry.Metadata.State != "held" || len(entry.Metadata.Sources) != 0 {
		t.Fatalf("reopened presumption: %+v %v", entry, err)
	}
}

func TestPresumptionStoredBeforeSetAsideKeepsItsBytes(t *testing.T) {
	memory.WithSQLLog(t, checkPresumptionStoredBeforeSetAsideKeepsItsBytes)
}

func checkPresumptionStoredBeforeSetAsideKeepsItsBytes(t *testing.T, backend *memory.TestLog) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	line := `{"revision":1,"change":{"scope":"user","id":"preference-tables","request_id":"extract-0","expected_revision":0,` +
		`"content":"The owner prefers tables.","metadata":{"kind":"inferred","state":"active","sources":[` +
		`{"workspace":"/tmp/source","run_id":"R1","sequence":1,"sha256":"` + strings.Repeat("a", 64) + `","quote":"표로 보니까 좋네","end":8,"speaker":"owner"},` +
		`{"workspace":"/tmp/source","run_id":"R1","sequence":2,"sha256":"` + strings.Repeat("a", 64) + `","quote":"표가 낫다","end":5,"speaker":"owner"}],` +
		`"reason":"Seen in two sessions","v":1,"type":"preference","uid":"m-bbbbbbbbbbbbbbbbbbbb",` +
		`"presumption":{"sessions":["S1","S2"],"confirmed_in":"S2"}}},"origin":{"kind":"memory_policy","run_id":"R9"},"time":"2026-11-01T00:00:00Z"}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatalf("a stored presumption no longer loads: %v", err)
	}
	defer store.Close()
	key := memory.Key{Scope: "user", ID: "preference-tables"}
	check := func(stage string) {
		t.Helper()
		entry, err := store.Get(key)
		if err != nil || entry.Revision != 1 || entry.Metadata.SetAside != nil || !entry.Metadata.Presumed() {
			t.Fatalf("%s: %+v %v", stage, entry, err)
		}
		want := memory.BundleHeader + memory.BundlePresumedNote + `{"type":"preference","scope":"user","name":"preference-tables",` +
			`"text":"The owner prefers tables.","basis":"presumed","evidence":["표로 보니까 좋네","표가 낫다"]}` + "\n"
		if got := rendered(t, entry); got != want {
			t.Fatalf("%s rendered:\n%s\nwant:\n%s", stage, got, want)
		}
		history, err := store.History(key)
		if raw, marshalErr := history[0].MarshalJSON(); err != nil || marshalErr != nil || string(raw) != line {
			t.Fatalf("%s stored bytes changed: %s", stage, raw)
		}
	}
	check("replayed")
	elsewhere := presumptionSource(9, "다른 말")
	if _, settled, _, err := store.ApplyForget(t.Context(), forgetMark(elsewhere, "forget-09", true, 0), memory.Origin{Kind: "owner"},
		&memory.Sessions{Of: map[memory.Source]string{firstSaid: "S1", secondSaid: "S2"}}); err != nil || len(settled) != 0 {
		t.Fatalf("an unrelated forget settled %+v: %v", settled, err)
	}
	check("after an unrelated forget")
}

func TestPresumptionSetAsideShape(t *testing.T) {
	meta := func(state string, live, aside []memory.Source, presumption *memory.Presumption) *memory.Metadata {
		return &memory.Metadata{V: memory.TypedVersion, Type: "preference", UID: "m-bbbbbbbbbbbbbbbbbbbb", Kind: "inferred",
			State: state, Reason: "Seen", Sources: live, SetAside: aside, Presumption: presumption}
	}
	one := &memory.Presumption{Sessions: []string{"S2"}}
	for name, valid := range map[string]*memory.Metadata{
		"held with one set aside": meta("held", []memory.Source{secondSaid}, []memory.Source{firstSaid}, one),
		"held without a live one": meta("held", nil, []memory.Source{firstSaid}, &memory.Presumption{Sessions: []string{}}),
	} {
		if err := valid.Validate(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	explicit := meta("active", []memory.Source{secondSaid}, []memory.Source{firstSaid}, nil)
	explicit.Kind = "explicit"
	for name, invalid := range map[string]*memory.Metadata{
		"active without a live one": meta("active", nil, []memory.Source{firstSaid}, &memory.Presumption{Sessions: []string{}}),
		"not a presumption":         explicit,
		"repeats a live source":     meta("held", []memory.Source{secondSaid}, []memory.Source{secondSaid}, one),
	} {
		if err := invalid.Validate(); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

var (
	thirdSaid     = presumptionSource(3, "역시 표가 최고야")
	threeSessions = &memory.Sessions{Of: map[memory.Source]string{firstSaid: "S1", secondSaid: "S2", thirdSaid: "S3"},
		Times: map[memory.Source]time.Time{firstSaid: time.Unix(1, 0), secondSaid: time.Unix(2, 0), thirdSaid: time.Unix(3, 0)}}
	policyOrigin = memory.Origin{Kind: "memory_policy", RunID: "R9"}
)

func TestPresumptionReplayKeepsItsReceipt(t *testing.T) {
	memory.WithSQLLog(t, checkPresumptionReplayKeepsItsReceipt)
}

func checkPresumptionReplayKeepsItsReceipt(t *testing.T, backend *memory.TestLog) {
	ctx, owner := t.Context(), memory.Origin{Kind: "owner"}
	store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	presumed := applyPresumption(t, store)
	mark, settled, _, err := store.ApplyForget(ctx, forgetMark(firstSaid, "forget-01", true, 0), owner, threeSessions)
	if err != nil || len(settled) != 1 {
		t.Fatalf("forget settled %+v: %v", settled, err)
	}
	extraction := memory.Change{Key: presumed.Key, RequestID: "extract-1", ExpectedRevision: settled[0].Revision, Content: presumed.Content,
		Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference", UID: presumed.Metadata.UID, Kind: "inferred", State: "active",
			Reason: "Seen in two sessions", Presumption: &memory.Presumption{Sessions: []string{"S2", "S3"}, ConfirmedIn: "S3"},
			Sources: []memory.Source{thirdSaid, secondSaid}}}
	committed, err := store.Apply(ctx, extraction, policyOrigin)
	if err != nil || !slices.Equal(committed.Metadata.SetAside, []memory.Source{firstSaid}) {
		t.Fatalf("extraction revision: %+v %v", committed.Metadata, err)
	}
	if _, settled, _, err = store.ApplyForget(ctx, forgetMark(firstSaid, "lift-01", false, mark.Revision), owner, threeSessions); err != nil ||
		len(settled) != 1 || settled[0].Metadata.SetAside != nil {
		t.Fatalf("lift settled %+v: %v", settled, err)
	}

	replayed, err := store.Apply(ctx, extraction, policyOrigin)
	if err != nil || replayed.Revision != committed.Revision || !slices.Equal(replayed.Metadata.SetAside, []memory.Source{firstSaid}) {
		t.Fatalf("replayed extraction: %+v %v", replayed, err)
	}
	if entry, found, err := store.Receipt(ctx, extraction, policyOrigin); err != nil || !found || entry.Revision != committed.Revision {
		t.Fatalf("receipt: %+v %t %v", entry, found, err)
	}
	other := extraction
	other.Content = "The owner prefers lists."
	named := extraction
	named.Metadata = extraction.Metadata.Clone()
	named.Metadata.SetAside = []memory.Source{presumptionSource(7, "다른 말")}
	for name, change := range map[string]memory.Change{"other content": other, "another set-aside list": named} {
		if _, err := store.Apply(ctx, change, policyOrigin); !errors.Is(err, memory.ErrConflict) {
			t.Fatalf("a request reused for %s was accepted: %v", name, err)
		}
	}
}

func TestPresumptionInterruptedSettleIsFinished(t *testing.T) {
	memory.WithSQLLog(t, checkPresumptionInterruptedSettleIsFinished)
}

func checkPresumptionInterruptedSettleIsFinished(t *testing.T, backend *memory.TestLog) {
	ctx, owner := t.Context(), memory.Origin{Kind: "owner"}
	store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	presumed := applyPresumption(t, store)
	if _, err := store.Apply(ctx, forgetMark(firstSaid, "forget-01", true, 0), owner); err != nil {
		t.Fatal(err)
	}
	if entry, err := store.Get(presumed.Key); err != nil || entry.Revision != presumed.Revision || !entry.Metadata.Presumed() {
		t.Fatalf("settled before the retry: %+v %v", entry, err)
	}
	settled, _, err := store.SettlePresumptions(ctx, "forget-01", owner, twoSessions)
	if err != nil || len(settled) != 1 || settled[0].Key != presumed.Key || settled[0].Metadata.State != "held" ||
		!slices.Equal(settled[0].Metadata.SetAside, []memory.Source{firstSaid}) {
		t.Fatalf("retried settle: %+v %v", settled, err)
	}
	if again, _, err := store.SettlePresumptions(ctx, "forget-01", owner, twoSessions); err != nil || len(again) != 0 {
		t.Fatalf("settling a third time: %+v %v", again, err)
	}
}

func TestPresumptionRedactionPathsPointIntoTheFirstRecord(t *testing.T) {
	memory.WithSQLLog(t, checkPresumptionRedactionPathsPointIntoTheFirstRecord)
}

func checkPresumptionRedactionPathsPointIntoTheFirstRecord(t *testing.T, backend *memory.TestLog) {
	ctx, owner := t.Context(), memory.Origin{Kind: "owner"}
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	presumed, err := store.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "preference-tables"}, RequestID: "extract-0",
		Content: "The owner prefers tables.", Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference",
			UID: "m-bbbbbbbbbbbbbbbbbbbb", Kind: "inferred", State: "active", Reason: "Seen in three sessions",
			Presumption: &memory.Presumption{Sessions: []string{"S1", "S2", "S3"}, ConfirmedIn: "S3"},
			Sources:     []memory.Source{firstSaid, secondSaid, thirdSaid}}}, policyOrigin)
	if err != nil {
		t.Fatal(err)
	}
	for i, source := range []memory.Source{firstSaid, secondSaid} {
		mark, err := store.Apply(ctx, forgetMark(source, fmt.Sprintf("mark-%02d", i+1), true, 0), owner)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Erase(ctx, memory.EraseRequest{Keys: []memory.Key{mark.Key}, RequestID: fmt.Sprintf("erase-%d", i+1),
			Origin: owner, Sessions: threeSessions, Requote: func(other memory.Source) (string, bool) {
				if other == source {
					return memory.Mask(other.Quote), true
				}
				return "", false
			}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if store, err = backend.Open(t, path); err != nil {
		t.Fatalf("the ledger does not replay: %v", err)
	}
	defer store.Close()
	history, err := store.History(presumed.Key)
	if err != nil || len(history) != 1 || history[0].Redacted == nil {
		t.Fatalf("history: %+v %v", history, err)
	}
	digest := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	redacted, meta := history[0].Redacted, history[0].Change.Metadata
	if redacted.Fields["/change/metadata/sources/0/quote"] != digest(firstSaid.Quote) ||
		redacted.Fields["/change/metadata/sources/1/quote"] != digest(secondSaid.Quote) ||
		!slices.Equal(redacted.Removed["sources"], []int{0, 1}) || !slices.Equal(meta.Sources, []memory.Source{thirdSaid}) {
		t.Fatalf("redaction %+v, sources %+v", redacted, meta.Sources)
	}
}
