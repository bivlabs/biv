package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

type applicabilityFixture struct {
	e      *Engine
	key    memory.ControlKey
	access MemoryApplicabilityAccess
	path   string
	now    time.Time
}

func newApplicabilityFixture(t *testing.T) *applicabilityFixture {
	t.Helper()
	f := &applicabilityFixture{path: t.TempDir(), now: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)}
	store, err := testLedger(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	f.e = &Engine{ctx: t.Context(), Memory: store, runs: map[RunID]*activeRun{}, goals: map[string]*goalJournal{}}
	f.e.config.Clock = func() time.Time { return f.now }
	t.Cleanup(func() {
		if err := f.e.Memory.Close(); err != nil {
			t.Error(err)
		}
	})
	workspace := t.TempDir()
	run := Run{ID: "manager", State: Completed, SessionID: "manager", SessionIndex: 1,
		Request: Request{Workspace: workspace, MemoryScope: "all", RequestID: "manager", Prompt: "Manage common memory."}}
	f.e.runs[run.ID] = &activeRun{journal: aarJournal(t, run)}
	f.key = memory.ControlKey{Workspace: workspace, SessionID: "manager"}
	f.access = MemoryApplicabilityAccess{Owner: true, Principal: "owner", CanChange: true,
		Run:    func(id RunID) bool { _, err := f.e.MemoryControl(t.Context(), f.key); return err == nil },
		Key:    func(key memory.Key) bool { _, err := f.e.MemoryControl(t.Context(), f.key); return err == nil },
		Source: func(source memory.Source) bool { _, err := f.e.MemoryControl(t.Context(), f.key); return err == nil },
		Commit: func(ctx context.Context, append func() error) error { return append() }}
	return f
}

func (f *applicabilityFixture) source(t *testing.T, id, workspace, text string) memory.Source {
	t.Helper()
	run := Run{ID: RunID(id), State: Completed, SessionID: SessionID(id), SessionIndex: 1,
		Request: Request{Workspace: workspace, Prompt: text, RequestID: id, MemoryScope: "workspace"}}
	j := aarJournal(t, run, Event{Kind: "message", Owner: &OwnerMark{}, Message: &provider.Message{Role: provider.User, Content: text}})
	f.e.runs[run.ID] = &activeRun{journal: j}
	facts, err := f.e.sourceFactsLocked(t.Context(), memory.Source{RunID: id, Sequence: 2})
	if err != nil {
		t.Fatal(err)
	}
	return memory.Source{Workspace: workspace, RunID: id, Sequence: 2, SHA256: facts.sha256,
		Quote: text, End: len([]rune(text)), Speaker: "owner"}
}

func (f *applicabilityFixture) note(t *testing.T, id, workspace, kind, text string) memory.Entry {
	t.Helper()
	source := f.source(t, id, workspace, text)
	project, err := f.e.Memory.ProjectFor(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if project == "" {
		project = randomMemoryID("p-", 16)
	}
	meta := &memory.Metadata{V: 1, Type: kind, UID: randomMemoryID("m-", 20), Project: project, Kind: "explicit", State: "active",
		Reason: "Original owner evidence", Sources: []memory.Source{source}}
	if kind == "preference" {
		meta.Kind, meta.State = "inferred", "held"
		meta.Presumption = &memory.Presumption{Sessions: []string{id}}
		expires := f.now.Add(memory.PresumptionLifetime)
		meta.ExpiresAt = &expires
	}
	if kind == "lesson" {
		meta.Kind, meta.State, meta.Subject, meta.Side = "observed", "held", "self", "improve"
		meta.Self = &memory.Self{Units: []string{id}}
		meta.Sources[0].Evidence = "owner"
	}
	entry, err := f.e.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: workspace, ID: kind + "-" + id},
		RequestID: id, Content: text, Metadata: meta}, memory.Origin{Kind: "memory_policy", RunID: "extract-" + id})
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func (f *applicabilityFixture) pair(t *testing.T) (memory.Entry, memory.Entry) {
	t.Helper()
	return f.note(t, "alpha", t.TempDir(), "preference", "The owner prefers concise replies."),
		f.note(t, "bravo", t.TempDir(), "preference", "The owner prefers concise replies.")
}

func (f *applicabilityFixture) list(t *testing.T, id string) []MemoryApplicabilityItem {
	t.Helper()
	list, err := f.e.ListMemoryApplicability(t.Context(), MemoryApplicabilityQuery{ControlKey: f.key, ID: id}, f.access)
	if err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func (f *applicabilityFixture) change(item MemoryApplicabilityItem, action, request string) MemoryApplicabilityChange {
	return MemoryApplicabilityChange{Version: 1, ControlKey: f.key, ID: item.ID, ExpectedRevision: item.Revision,
		Digest: item.Digest, Token: item.Token, Action: action, RequestID: request, OwnerInput: &struct{}{}}
}

func (f *applicabilityFixture) apply(t *testing.T, change MemoryApplicabilityChange) MemoryApplicabilityReceipt {
	t.Helper()
	receipt, err := f.e.ChangeMemoryApplicability(t.Context(), change, f.access)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func (f *applicabilityFixture) revise(t *testing.T, entry memory.Entry, request string, alter func(*memory.Change)) memory.Entry {
	t.Helper()
	change := memory.Change{Key: entry.Key, RequestID: request, ExpectedRevision: entry.Revision, Content: entry.Content, Metadata: entry.Metadata.Clone()}
	alter(&change)
	next, err := f.e.Memory.Apply(t.Context(), change, memory.Origin{Kind: "memory_policy", RunID: "extract-" + request})
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func applicabilityCode(t *testing.T, err error, want string) {
	t.Helper()
	var typed *MemoryApplicabilityError
	if !errors.As(err, &typed) || typed.Code != "memory_applicability_"+want {
		t.Fatalf("wanted %s, got %v", want, err)
	}
}

func TestMemoryApplicabilityFrozenBasisSurvivesAccumulationAndExactReplay(t *testing.T) {
	f := newApplicabilityFixture(t)
	a, b := f.pair(t)
	before := ledgerBytes(t, f.path)
	items := f.list(t, "")
	if len(items) != 1 || items[0].State != "pending" || items[0].ProjectCount != 2 || items[0].Text != a.Content ||
		!slices.Equal(items[0].AllowedActions, []string{"confirm", "dismiss"}) || items[0].Token == "" {
		t.Fatalf("exact two-project preview missing: %+v", items)
	}
	after := ledgerBytes(t, f.path)
	if !bytes.Equal(before, after) {
		t.Fatal("GET wrote durable memory")
	}
	confirm := f.change(items[0], "confirm", "consent")
	first := f.apply(t, confirm)
	if first.State != "active" || first.Revision != 3 {
		t.Fatalf("wrong receipt: %+v", first)
	}
	approved := f.list(t, "")[0]
	for i := 0; i < 9; i++ {
		source := f.source(t, fmt.Sprintf("added-%d", i), a.Workspace, a.Content)
		a = f.revise(t, a, fmt.Sprintf("observe-%d", i), func(c *memory.Change) {
			c.Metadata.Sources = append([]memory.Source{source}, c.Metadata.Sources...)
			if len(c.Metadata.Sources) > 8 {
				c.Metadata.Sources = c.Metadata.Sources[:8]
			}
			c.Metadata.State, c.Metadata.ExpiresAt = "active", nil
			c.Metadata.Presumption = &memory.Presumption{Sessions: []string{"alpha", source.RunID}, ConfirmedIn: source.RunID}
		})
	}
	f.note(t, "delta", t.TempDir(), "preference", b.Content)
	current := f.list(t, "")[0]
	if current.State != "active" || current.Revision != first.Revision || current.Digest != approved.Digest ||
		current.ExpiresAt == nil || !current.ExpiresAt.Equal(*approved.ExpiresAt) {
		t.Fatalf("source eviction or aggregation changed consent: before=%+v after=%+v", approved, current)
	}
	f.apply(t, f.change(current, "withdraw", "withdraw"))
	f.now = f.now.Add(10 * time.Minute)
	if err := f.e.Memory.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.e.Memory, err = testLedger(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	f.e.applicability = memoryApplicabilityState{}
	replay := f.apply(t, confirm)
	if !reflect.DeepEqual(replay, first) || f.list(t, "")[0].State != "withdrawn" {
		t.Fatal("receipt replay revived or changed consent")
	}
	changed := confirm
	changed.Token += "changed"
	_, err = f.e.ChangeMemoryApplicability(t.Context(), changed, f.access)
	applicabilityCode(t, err, "request_conflict")
	rows, err := f.e.Memory.Records()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte(confirm.Token)) {
		t.Fatal("raw preview token reached durable records")
	}
	if got := f.list(t, "")[0]; len(got.AllowedActions) != 0 || got.Token != "" {
		t.Fatalf("withdrawn default list offered reactivation: %+v", got)
	}
	review := f.list(t, current.ID)[0]
	if !slices.Contains(review.AllowedActions, "confirm") {
		t.Fatalf("explicit review cannot request new consent: %+v", review)
	}
}

func TestMemoryApplicabilityNeverSubstitutesNewBasisAfterInvalidation(t *testing.T) {
	for _, mutation := range []string{"body", "detail", "retract", "unresolved", "source-off", "expired", "expiry-unknown"} {
		t.Run(mutation, func(t *testing.T) {
			f := newApplicabilityFixture(t)
			a, _ := f.pair(t)
			pending := f.list(t, "")[0]
			f.apply(t, f.change(pending, "confirm", "consent"))
			original := a
			if mutation == "source-off" {
				key := memory.ControlKey{Workspace: a.Workspace, SessionID: "alpha"}
				receipt, err := f.e.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: key, RequestID: "off", Mode: memory.MemoryOff}, MemoryControlAccess{Workspace: true})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.e.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: key, RequestID: "on", ExpectedRevision: receipt.Revision, Mode: memory.MemoryOn}, MemoryControlAccess{Workspace: true}); err != nil {
					t.Fatal(err)
				}
			} else {
				a = f.revise(t, a, "invalidate", func(c *memory.Change) {
					switch mutation {
					case "body":
						c.Content += " Changed."
					case "detail":
						c.Metadata.Detail = "Different substantive explanation."
					case "retract":
						c.Retract, c.Content = true, ""
					case "unresolved":
						c.Metadata.State = "unresolved"
					case "expired":
						at := f.now.Add(-time.Hour)
						c.Metadata.ExpiresAt = &at
					case "expiry-unknown":
						c.Metadata.ExpiryUnknown = true
					}
				})
				f.revise(t, a, "restore", func(c *memory.Change) { c.Content, c.Metadata = original.Content, original.Metadata.Clone() })
			}
			f.note(t, "delta", t.TempDir(), "preference", original.Content)
			item := f.list(t, "")[0]
			if item.State != "held" || item.Reason == "" || !slices.Equal(item.AllowedActions, []string{"withdraw"}) {
				t.Fatalf("invalidation or restore silently reactivated with another project: %+v", item)
			}
		})
	}
}

func TestMemoryApplicabilityOpaqueWithdrawalAndCurrentReceiptAuthority(t *testing.T) {
	f := newApplicabilityFixture(t)
	a, _ := f.pair(t)
	full := f.list(t, "")[0]
	limited := f.access
	limited.Source = func(source memory.Source) bool { return source.Workspace != a.Workspace }
	list, err := f.e.ListMemoryApplicability(t.Context(), MemoryApplicabilityQuery{ControlKey: f.key}, limited)
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("unreadable pending evidence leaked: %+v %v", list, err)
	}
	confirm := f.change(full, "confirm", "consent")
	f.apply(t, confirm)
	list, err = f.e.ListMemoryApplicability(t.Context(), MemoryApplicabilityQuery{ControlKey: f.key}, limited)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("opaque decision unavailable: %+v %v", list, err)
	}
	opaque := list.Items[0]
	if opaque.Text != "" || opaque.Type != "" || opaque.Basis != "" || opaque.ProjectCount != 0 || opaque.ExpiresAt != nil ||
		opaque.Subject != "" || opaque.Side != "" || !slices.Equal(opaque.AllowedActions, []string{"withdraw"}) || opaque.Token == "" {
		t.Fatalf("opaque decision leaked original metadata: %+v", opaque)
	}
	_, err = f.e.ChangeMemoryApplicability(t.Context(), confirm, limited)
	applicabilityCode(t, err, "forbidden")
	withdraw := f.change(opaque, "withdraw", "withdraw")
	receipt, err := f.e.ChangeMemoryApplicability(t.Context(), withdraw, limited)
	if err != nil || receipt.State != "withdrawn" {
		t.Fatalf("opaque withdrawal failed: %+v %v", receipt, err)
	}
	if _, err := f.e.ChangeMemoryApplicability(t.Context(), withdraw, limited); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryApplicabilityPreviewBindsPrincipalContextActionDigestAndBoot(t *testing.T) {
	for _, change := range []string{"principal", "context", "action", "digest", "revision", "expired", "boot", "token", "source", "mode", "ceiling"} {
		t.Run(change, func(t *testing.T) {
			f := newApplicabilityFixture(t)
			a, _ := f.pair(t)
			item := f.list(t, "")[0]
			input, access := f.change(item, "confirm", "consent"), f.access
			want := "stale"
			switch change {
			case "principal":
				access.Principal = "other"
			case "context":
				input.ControlKey = memory.ControlKey{Workspace: a.Workspace, SessionID: "alpha"}
			case "action":
				input.Action = "declare"
			case "digest":
				input.Digest = strings.Repeat("a", 64)
			case "revision":
				input.ExpectedRevision++
			case "expired":
				f.now = f.now.Add(5 * time.Minute)
			case "boot":
				f.e.applicability = memoryApplicabilityState{}
			case "token":
				input.Token += "x"
			case "source":
				f.revise(t, a, "changed", func(c *memory.Change) { c.Content += " New." })
			case "mode":
				_, err := f.e.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: f.key, RequestID: "off", Mode: memory.MemoryOff}, MemoryControlAccess{User: true, Workspace: true})
				if err != nil {
					t.Fatal(err)
				}
				want = "learning_disabled"
			case "ceiling":
				f.e.runs["manager"].journal.run.Request.MemoryScope = "workspace"
				want = "learning_disabled"
			}
			_, err := f.e.ChangeMemoryApplicability(t.Context(), input, access)
			applicabilityCode(t, err, want)
			snapshot, err := f.e.Memory.ApplicabilitySnapshot()
			if err != nil || len(snapshot.Decisions) != 0 {
				t.Fatalf("rejected preview changed decisions: %+v %v", snapshot, err)
			}
		})
	}
}

func TestMemoryApplicabilityDeclarationAndReadOnlyMode(t *testing.T) {
	for _, kind := range []string{"preference", "boundary", "agreement"} {
		t.Run(kind, func(t *testing.T) {
			f := newApplicabilityFixture(t)
			note := f.note(t, "explicit", f.key.Workspace, kind, "The owner prefers detailed source references.")
			if kind == "preference" {
				note = f.revise(t, note, "explicit-preference", func(c *memory.Change) {
					c.Metadata.Kind, c.Metadata.State, c.Metadata.Presumption = "explicit", "active", nil
				})
			}
			query := MemoryApplicabilityQuery{ControlKey: f.key, LocalUID: note.Metadata.UID, LocalRevision: note.Revision}
			list, err := f.e.ListMemoryApplicability(t.Context(), query, f.access)
			if err != nil || len(list.Items) != 1 || list.Items[0].ProjectCount != 1 || !slices.Equal(list.Items[0].AllowedActions, []string{"declare"}) {
				t.Fatalf("local declaration: %+v %v", list, err)
			}
			f.apply(t, f.change(list.Items[0], "declare", "declare"))
			read := f.access
			read.CanChange = false
			list, err = f.e.ListMemoryApplicability(t.Context(), query, read)
			if err != nil || len(list.Items) != 1 || list.Items[0].Text != note.Content || len(list.Items[0].AllowedActions) != 0 || list.Items[0].Token != "" {
				t.Fatalf("read-only view: %+v %v", list, err)
			}
			query.LocalRevision++
			_, err = f.e.ListMemoryApplicability(t.Context(), query, read)
			applicabilityCode(t, err, "stale")
		})
	}
}

func TestMemoryApplicabilityConcurrentCASAndStablePagination(t *testing.T) {
	f := newApplicabilityFixture(t)
	f.pair(t)
	item := f.list(t, "")[0]
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start, results := make(chan struct{}), make(chan error, 2)
	for _, request := range []string{"first", "second"} {
		go func() {
			<-start
			_, err := f.e.ChangeMemoryApplicability(ctx, f.change(item, "confirm", request), f.access)
			results <- err
		}()
	}
	close(start)
	wins := 0
	for range 2 {
		if err := <-results; err == nil {
			wins++
		} else {
			applicabilityCode(t, err, "stale")
		}
	}
	if wins != 1 {
		t.Fatalf("concurrent decisions committed %d times", wins)
	}
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			f.note(t, fmt.Sprintf("page-%d-%d", i, j), t.TempDir(), "preference", fmt.Sprintf("Preference %d.", i))
		}
	}
	query := MemoryApplicabilityQuery{ControlKey: f.key, Limit: 1}
	var ids []string
	firstCursor := ""
	for {
		page, err := f.e.ListMemoryApplicability(t.Context(), query, f.access)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("page: %+v %v", page, err)
		}
		ids = append(ids, page.Items[0].ID)
		if page.NextCursor == "" {
			break
		}
		if firstCursor == "" {
			firstCursor = page.NextCursor
		}
		query.Cursor = page.NextCursor
	}
	if len(ids) != 3 || !slices.IsSorted(ids) || ids[0] == ids[1] || ids[1] == ids[2] {
		t.Fatalf("pagination lost or repeated families: %v", ids)
	}
	query.Cursor = firstCursor
	for _, mutation := range []string{"principal", "filter", "signature"} {
		copy, access := query, f.access
		switch mutation {
		case "principal":
			access.Principal = "other"
		case "filter":
			copy.ID = ids[0]
		case "signature":
			copy.Cursor += "x"
		}
		_, err := f.e.ListMemoryApplicability(t.Context(), copy, access)
		applicabilityCode(t, err, "invalid")
	}
	body, sig, _ := strings.Cut(firstCursor, ".")
	decoded, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatal(err)
	}
	query.Cursor = base64.RawURLEncoding.EncodeToString(append([]byte(" "), decoded...)) + "." + sig
	_, err = f.e.ListMemoryApplicability(t.Context(), query, f.access)
	applicabilityCode(t, err, "invalid")
}

func TestMemoryApplicabilityManagementModesAndAtomicAuthority(t *testing.T) {
	for _, mode := range []memory.ControlMode{memory.MemoryOff, memory.RecallOnly} {
		t.Run(string(mode), func(t *testing.T) {
			f := newApplicabilityFixture(t)
			f.pair(t)
			item := f.list(t, "")[0]
			if _, err := f.e.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: f.key, RequestID: "mode", Mode: mode}, MemoryControlAccess{User: true, Workspace: true}); err != nil {
				t.Fatal(err)
			}
			got := f.list(t, "")[0]
			if slices.Contains(got.AllowedActions, "confirm") || !slices.Contains(got.AllowedActions, "dismiss") {
				t.Fatalf("mode widened learning or blocked dismissal: %+v", got)
			}
			f.apply(t, f.change(item, "dismiss", "dismiss"))
			if got := f.list(t, "")[0]; got.State != "dismissed" || len(got.AllowedActions) != 0 {
				t.Fatalf("dismissal reopened: %+v", got)
			}
		})
	}
	f := newApplicabilityFixture(t)
	f.pair(t)
	item := f.list(t, "")[0]
	denied := f.access
	denied.Commit = func(context.Context, func() error) error {
		return applicabilityError("forbidden", "Revoked before commit.")
	}
	_, err := f.e.ChangeMemoryApplicability(t.Context(), f.change(item, "confirm", "denied"), denied)
	applicabilityCode(t, err, "forbidden")
	snapshot, err := f.e.Memory.ApplicabilitySnapshot()
	if err != nil || len(snapshot.Decisions) != 0 {
		t.Fatalf("authority failure wrote consent: %+v %v", snapshot, err)
	}
	query := MemoryApplicabilityQuery{ControlKey: f.key}
	query.SessionID = "missing"
	_, err = f.e.ListMemoryApplicability(t.Context(), query, f.access)
	applicabilityCode(t, err, "session_not_found")
	query.ControlKey = f.key
	closed := f.access
	closed.Owner = false
	_, err = f.e.ListMemoryApplicability(t.Context(), query, closed)
	applicabilityCode(t, err, "forbidden")
}

func TestMemoryApplicabilityRevalidatesAfterAuthorizationAndPreservesExpiryCap(t *testing.T) {
	f := newApplicabilityFixture(t)
	a, _ := f.pair(t)
	item := f.list(t, "")[0]
	access := f.access
	changed := false
	access.Source = func(source memory.Source) bool {
		if !changed {
			changed = true
			f.revise(t, a, "changed", func(c *memory.Change) { c.Metadata.Detail = "A substantive correction." })
		}
		return true
	}
	_, err := f.e.ChangeMemoryApplicability(t.Context(), f.change(item, "confirm", "stale"), access)
	applicabilityCode(t, err, "stale")
	f = newApplicabilityFixture(t)
	a, _ = f.pair(t)
	item = f.list(t, "")[0]
	f.apply(t, f.change(item, "confirm", "consent"))
	f.revise(t, a, "aggregate", func(c *memory.Change) {
		c.Metadata.State = "active"
		c.Metadata.ExpiresAt = nil
		c.Metadata.Presumption = &memory.Presumption{Sessions: []string{"alpha", "another"}, ConfirmedIn: "another"}
	})
	a, err = f.e.Memory.Get(a.Key)
	if err != nil {
		t.Fatal(err)
	}
	shorter := f.now.Add(time.Hour)
	f.revise(t, a, "shorter", func(c *memory.Change) { c.Metadata.ExpiresAt = &shorter })
	if got := f.list(t, "")[0]; got.ExpiresAt == nil || !got.ExpiresAt.Equal(shorter) {
		t.Fatalf("current shorter expiry was not retained: %+v", got)
	}
	f.now = *item.ExpiresAt
	if got := f.list(t, "")[0]; got.State != "held" || got.Reason != "expired" {
		t.Fatalf("automatic TTL removal extended consent: %+v", got)
	}
}

func TestMemoryApplicabilityOriginalSourceClassificationsAreEnforced(t *testing.T) {
	for _, changed := range []string{"pasted", "unmarked", "quote", "hash", "unknown-expiry", "unresolved", "wrong-self-evidence"} {
		t.Run(changed, func(t *testing.T) {
			f := newApplicabilityFixture(t)
			kind := "preference"
			if changed == "wrong-self-evidence" {
				kind = "lesson"
			}
			a := f.note(t, "alpha", t.TempDir(), kind, "Inspect exact original evidence.")
			f.note(t, "bravo", t.TempDir(), kind, a.Content)
			if changed == "pasted" || changed == "unmarked" {
				j := f.e.runs["alpha"].journal
				event := Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: a.Content}}
				if changed == "pasted" {
					event.Owner = &OwnerMark{Pasted: []memory.Span{{Start: 0, End: len([]rune(a.Content))}}}
				}
				if err := j.append(event); err != nil {
					t.Fatal(err)
				}
				facts, err := f.e.sourceFactsLocked(t.Context(), memory.Source{RunID: "alpha", Sequence: 3})
				if err != nil {
					t.Fatal(err)
				}
				f.revise(t, a, "alter", func(c *memory.Change) {
					s := &c.Metadata.Sources[0]
					s.Sequence = 3
					s.SHA256 = facts.sha256
					s.Speaker = facts.speakerOf(s.Start, s.End)
				})
			} else {
				f.revise(t, a, "alter", func(c *memory.Change) {
					switch changed {
					case "quote":
						c.Metadata.Sources[0].Quote = "Different quote."
					case "hash":
						c.Metadata.Sources[0].SHA256 = strings.Repeat("a", 64)
					case "unknown-expiry":
						c.Metadata.ExpiryUnknown = true
					case "unresolved":
						c.Metadata.State = "unresolved"
					case "wrong-self-evidence":
						c.Metadata.Sources[0].Evidence = "receipt"
					}
				})
			}
			if got := f.list(t, ""); len(got) != 0 {
				t.Fatalf("unproven source became a common candidate: %+v", got)
			}
		})
	}
}

func TestMemoryApplicabilityRechecksWholeEvidenceAfterDigestPreservingRedaction(t *testing.T) {
	f := newApplicabilityFixture(t)
	var first memory.Entry
	for _, id := range []string{"alpha", "bravo"} {
		entry := f.note(t, id, t.TempDir(), "lesson", "Inspect exact original evidence.")
		j := f.e.runs[RunID(id)].journal
		if err := j.append(Event{Kind: "recovery_decision", Recovery: &RecoveryDecision{FailureReason: "The original check failed."}}); err != nil {
			t.Fatal(err)
		}
		facts, err := f.e.sourceFactsLocked(t.Context(), memory.Source{RunID: id, Sequence: 3})
		if err != nil {
			t.Fatal(err)
		}
		entry = f.revise(t, entry, "receipt-"+id, func(c *memory.Change) {
			c.Metadata.Sources = []memory.Source{{Workspace: entry.Workspace, RunID: id, Sequence: 3, SHA256: facts.sha256, Speaker: facts.speaker, Evidence: "failure"}}
		})
		if id == "alpha" {
			first = entry
		}
	}
	item := f.list(t, "")[0]
	f.apply(t, f.change(item, "confirm", "consent"))
	source := first.Metadata.Sources[0]
	before, err := f.e.sourceFactsLocked(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if err := redactEventsLocked(f.e.runs, "redact-source", []ErasedEvent{{RunID: "alpha", Sequence: 3, Fields: []ErasedRange{{Path: "/recovery/failure_reason", Start: 0, End: len([]rune(before.text))}}}}); err != nil {
		t.Fatal(err)
	}
	after, err := f.e.sourceFactsLocked(t.Context(), source)
	if err != nil || before.sha256 != after.sha256 || before.text == after.text {
		t.Fatalf("fixture did not preserve the original digest while masking text: %+v %+v %v", before, after, err)
	}
	if got := f.list(t, "")[0]; got.State != "held" || got.Reason != "basis_changed" {
		t.Fatalf("initial hash alone revived erased whole evidence: %+v", got)
	}
}

func TestMemoryApplicabilityErasureKeepsReceiptButStopsUse(t *testing.T) {
	f := newApplicabilityFixture(t)
	a, _ := f.pair(t)
	item := f.list(t, "")[0]
	confirm := f.change(item, "confirm", "consent")
	receipt := f.apply(t, confirm)
	scope, err := f.e.EraseScope(t.Context(), EraseRequest{Records: []memory.Key{a.Key}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.e.Erase(t.Context(), EraseRequest{Records: []memory.Key{a.Key}, RequestID: "erase", Token: scope.Token, OwnerInput: &OwnerInput{}}); err != nil {
		t.Fatal(err)
	}
	got := f.list(t, "")[0]
	if got.State != "held" || got.Text != "" || !slices.Equal(got.AllowedActions, []string{"withdraw"}) {
		t.Fatalf("erased basis still visible or active: %+v", got)
	}
	if replay := f.apply(t, confirm); !reflect.DeepEqual(replay, receipt) {
		t.Fatalf("erasure rewrote original receipt: %+v", replay)
	}
	f.apply(t, f.change(got, "withdraw", "withdraw"))
}

func TestMemoryApplicabilityRechecksNewManagementRunsBeforeCommit(t *testing.T) {
	f := newApplicabilityFixture(t)
	f.pair(t)
	item := f.list(t, "")[0]
	access := f.access
	access.Run = func(id RunID) bool { return id != "new-manager" }
	added := false
	access.Source = func(memory.Source) bool {
		if !added {
			added = true
			run := Run{ID: "new-manager", SessionID: "manager", SessionIndex: 2, State: Completed, Request: Request{Workspace: f.key.Workspace, MemoryScope: "all"}}
			f.e.runs[run.ID] = &activeRun{journal: aarJournal(t, run)}
		}
		return true
	}
	_, err := f.e.ChangeMemoryApplicability(t.Context(), f.change(item, "confirm", "consent"), access)
	applicabilityCode(t, err, "forbidden")
	snapshot, err := f.e.Memory.ApplicabilitySnapshot()
	if err != nil || len(snapshot.Decisions) != 0 {
		t.Fatalf("new unreadable management run was ignored: %+v %v", snapshot, err)
	}
}
