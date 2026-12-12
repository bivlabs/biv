package gate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type holdProbe struct {
	handling []string
	asked    []string
	pending  int
	claims   int
	runs     int
}

func (p *holdProbe) bind(g Gate) Gate {
	g.Ports.RecordActions = func(_ []tools.Action, _, handling string) error {
		p.handling = append(p.handling, handling)
		return nil
	}
	g.Ports.AwaitApproval = func(ctx context.Context, _ provider.ToolCall, d *tools.Danger) error {
		p.asked = append(p.asked, d.Class)
		if c := PendingConfirmation(ctx); c != nil && c.State != "" {
			p.pending++
		}
		return tools.ErrPermission
	}
	claim, run := g.Ports.Claim, g.Ports.Run
	g.Ports.Claim = func() (func(), error) { p.claims++; return claim() }
	g.Ports.Run = func(ctx context.Context, call provider.ToolCall) (string, error) { p.runs++; return run(ctx, call) }
	return g
}

func (p *holdProbe) check(t *testing.T, r Result, err error, held bool, class string) {
	t.Helper()
	var receipt struct{ Refused, Class string }
	var jsonErr error
	if !held {
		jsonErr = json.Unmarshal([]byte(r.Output), &receipt)
	}
	want := holdProbe{handling: []string{"refuse"}}
	if held {
		want = holdProbe{handling: []string{"ask"}, asked: []string{class}, pending: 1}
	}
	if !errors.Is(err, tools.ErrPermission) || r.Attempted || !slices.Equal(p.handling, want.handling) ||
		!slices.Equal(p.asked, want.asked) || p.pending != want.pending || p.claims != 0 || p.runs != 0 ||
		!held && (jsonErr != nil || receipt.Refused != "needs_owner" || receipt.Class != class) {
		t.Fatalf("held=%v err=%v attempted=%v probe=%+v receipt=%+v/%v", held, err, r.Attempted, *p, receipt, jsonErr)
	}
}

var (
	declaredUnattendedRoot   = Policy{ApprovalPolicy: "granted", Unattended: true, DeclaredRoot: true, AllowWrite: true}
	childOfUnattendedRoot    = Policy{ApprovalPolicy: "granted", Unattended: true, Child: true, AllowWrite: true}
	childOfAttendedRoot      = Policy{ApprovalPolicy: "granted", Unattended: false, Child: true, AllowWrite: true}
	undeclaredUnattendedRoot = Policy{ApprovalPolicy: "granted", Unattended: true, DeclaredRoot: false, AllowWrite: true}
)

func TestOnlyDeclaredRootHoldsReviewableReplacement(t *testing.T) {
	rows := []struct {
		name   string
		policy Policy
		held   bool
	}{
		{"declared unattended root", declaredUnattendedRoot, true},
		{"child of unattended root", childOfUnattendedRoot, false},
		{"child of attended root", childOfAttendedRoot, false},
		{"undeclared unattended root", undeclaredUnattendedRoot, false},
	}
	calls := map[string]string{
		"write_file": `{"path":"note","content":"new"}`,
		"append_file": fmt.Sprintf(`{"path":"note","content":"new","restore_baseline":true,"expected_sha256":"%x"}`,
			sha256.Sum256([]byte("person"))),
	}
	for _, row := range rows {
		for name, args := range calls {
			t.Run(row.name+"/"+name, func(t *testing.T) {
				if !ReviewableFileEffect(name, tools.ReplaceFileClass) {
					t.Fatalf("%s is not a reviewable replacement", name)
				}
				ex := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Write: true}}
				path := filepath.Join(ex.Workspace, "note")
				if err := os.WriteFile(path, []byte("person"), 0600); err != nil {
					t.Fatal(err)
				}
				var probe holdProbe
				g := probe.bind(replacementGate(t, ex))
				r, err := g.Invoke(t.Context(), row.policy, provider.ToolCall{ID: "replace", Name: name, Arguments: []byte(args)})
				probe.check(t, r, err, row.held, tools.ReplaceFileClass)
				if data, readErr := os.ReadFile(path); readErr != nil || string(data) != "person" {
					t.Fatalf("file=%q err=%v", data, readErr)
				}
			})
		}
	}
}
