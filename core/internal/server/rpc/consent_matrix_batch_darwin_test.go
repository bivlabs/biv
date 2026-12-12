package rpc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	p "github.com/bivlabs/biv/core/protocol"
)

type matrixTrash func(*os.File, string) error

func (f matrixTrash) Trash(dir *os.File, name string) error { return f(dir, name) }

func TestConsentMatrixRow2Batch(t *testing.T) {
	t.Run("shipping-move", func(t *testing.T) {
		for _, a := range []p.Attendance{p.Attended, ""} {
			ws := matrixDir(t)
			t.Setenv("HOME", ws)
			if err := os.WriteFile(filepath.Join(ws, "one"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			m := matrixStart(t, ws, a, core.Config{}, provider.ToolCall{ID: "move", Name: "file_batch", Arguments: []byte(`{"targets":[{"source":"one","destination":"new"}]}`)})
			asks := 0
			m.finish(t, func(q p.Approval) {
				asks++
				if a != p.Attended {
					t.Fatalf("unbound hold %s", q.ID)
				}
				m.decide(t, q, p.DecisionApprove)
			})
			dest, err := os.ReadFile(filepath.Join(ws, "new"))
			if a == p.Attended {
				if err != nil || string(dest) != "original" || asks != 1 {
					t.Fatalf("destination=%q asks=%d err=%v", dest, asks, err)
				}
			} else if !errors.Is(err, os.ErrNotExist) || asks != 0 {
				t.Fatalf("unbound destination=%q asks=%d err=%v", dest, asks, err)
			}
		}
	})
	for _, surface := range []p.Attendance{p.Attended, p.Unattended} {
		for _, outcome := range []string{"allow", "deny", "refuse", "expire", "before", "partway"} {
			t.Run(string(surface)+"/"+outcome, func(t *testing.T) {
				ws, trash := matrixDir(t), matrixDir(t)
				t.Setenv("HOME", ws)
				write := func(name, content string) {
					t.Helper()
					if err := os.WriteFile(filepath.Join(ws, name), []byte(content), 0600); err != nil {
						t.Fatal(err)
					}
				}
				write("one", "first")
				write("two", "second")
				var offset atomic.Int64
				cfg := core.Config{Clock: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }, BatchTrash: matrixTrash(func(dir *os.File, name string) error {
					if err := os.Rename(filepath.Join(dir.Name(), name), filepath.Join(trash, name)); err != nil {
						return err
					}
					if name == "one" && outcome == "partway" {
						return os.WriteFile(filepath.Join(ws, "two"), []byte("intervening"), 0600)
					}
					return nil
				})}
				call := provider.ToolCall{ID: "batch", Name: "file_batch", Arguments: []byte(`{"targets":[{"source":"one"},{"source":"two","destination":"moved"}]}`)}
				m := matrixStart(t, ws, surface, cfg, call)
				var ids []string
				evs := m.finish(t, func(a p.Approval) {
					if slices.Contains(ids, a.ID) {
						t.Fatal("duplicate hold")
					}
					ids = append(ids, a.ID)
					if surface == p.Unattended {
						reviewer := decisionPeer(t, m.fixture, m.keys.Task.Token)
						q := invoke[p.ApprovalPairResult](t, reviewer, "approval/pair", p.ApprovalPairParams{Turn: p.TurnID(m.id), ID: a.ID})
						if q.Class != "protected_file_batch" || q.SHA256 != a.SHA256 || len(q.Targets) != 4 {
							t.Fatal(q)
						}
						m.manager = decisionPeer(t, m.fixture, p.PairingResponse(q.Challenge, ws, m.keys.Management.Token))
					}
					switch outcome {
					case "deny":
						m.decide(t, a, p.DecisionDeny)
					case "refuse":
						expectFault(t, m.task, "approval/decideProtected", p.ApprovalDecideParams{ID: a.ID, Revision: a.Revision, SHA256: a.SHA256, Decision: p.DecisionApprove, RequestKey: a.ID}, p.CodeBiv, "")
						m.decide(t, a, p.DecisionDeny)
					case "expire":
						offset.Store(int64(48 * time.Hour))
						rows, err := m.engine.Approvals(m.id)
						if err != nil || len(rows) != 1 || rows[0].State != "expired" {
							t.Fatalf("%v %v", rows, err)
						}
					case "before":
						if len(ids) == 1 {
							write("two", "intervening")
							m.decide(t, a, p.DecisionApprove)
						} else {
							m.decide(t, a, p.DecisionDeny)
						}
					default:
						m.decide(t, a, p.DecisionApprove)
					}
				})
				read := func(path, content string) {
					t.Helper()
					b, err := os.ReadFile(path)
					if content == "" {
						if !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("expected absent %s: %q %v", path, b, err)
						}
					} else if err != nil || string(b) != content {
						t.Fatalf("%s: %q %v", path, b, err)
					}
				}
				spent := outcome == "allow" || outcome == "partway"
				if spent {
					read(filepath.Join(ws, "one"), "")
					read(filepath.Join(trash, "one"), "first")
				} else {
					read(filepath.Join(ws, "one"), "first")
					read(filepath.Join(trash, "one"), "")
				}
				if outcome == "allow" {
					read(filepath.Join(ws, "two"), "")
					read(filepath.Join(ws, "moved"), "second")
				} else {
					want := "second"
					if outcome == "partway" || outcome == "before" {
						want = "intervening"
					}
					read(filepath.Join(ws, "two"), want)
					read(filepath.Join(ws, "moved"), "")
				}
				wantAsks := 1
				if outcome == "before" {
					wantAsks = 2
				}
				if len(ids) != wantAsks {
					t.Fatalf("asks=%d want=%d", len(ids), wantAsks)
				}
				if spent {
					var receipt tools.BatchOutcome
					for _, ev := range evs {
						if msg := ev.Message; msg != nil && msg.ToolCallID == "batch" {
							if err := json.Unmarshal([]byte(msg.Content), &receipt); err != nil {
								t.Fatalf("%s: %v", msg.Content, err)
							}
						}
					}
					want := []tools.BatchTarget{{Source: "one"}}
					if outcome == "allow" {
						want = append(want, tools.BatchTarget{Source: "two", Destination: "moved"})
					}
					if !receipt.ConsentSpent || !slices.Equal(receipt.Committed, want) {
						t.Fatalf("receipt=%+v want=%v", receipt, want)
					}
				}
			})
		}
	}
}
