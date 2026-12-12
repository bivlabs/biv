package rpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecordedRunReceipts(t *testing.T) {
	for _, surface := range []p.Attendance{p.Attended, p.Unattended} {
		for _, kind := range []string{"pending", "failed"} {
			t.Run(string(surface)+"/"+kind, func(t *testing.T) {
				ws := matrixDir(t)
				if err := os.WriteFile(filepath.Join(ws, "existing"), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
				f, e, _ := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{
					provider.OpenAI: viewModel{complete: func(_ context.Context, emit func(string) error) (provider.Turn, error) {
						if kind == "failed" {
							if err := emit("incomplete"); err != nil {
								return provider.Turn{}, err
							}
							return provider.Turn{}, &provider.HTTPError{Status: 400, ModelNamed: true}
						}
						return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "ask", Name: "write_file", Arguments: []byte(`{"path":"existing","content":"new"}`)}}}, nil
					}},
				}})
				if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
					t.Fatal(err)
				}
				keys := setupDecisionKeys(t, f, "fixture")
				screen := computerScreen{viewPeer: attendancePeer(t, f)}
				screen.trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
				h := receiptHello(keys.Task.Token)
				h.Client = p.ClientInfo{Name: "Biv", Version: "1"}
				screen.call(t, "hello", "session/initialize", h, new(p.InitializeResult))
				screen.call(t, "attach", "session/attach", p.AttachParams{}, new(p.AttachResult))
				task := decisionPeer(t, f, keys.Task.Token)
				if surface == p.Unattended {
					task = initializedAttendancePeer(t, f, keys.Task.Token)
				} else {
					pair := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Workspace: ws})
					_ = decisionPeer(t, f, p.PairingResponse(pair.Challenge, ws, keys.Management.Token))
				}
				th := invoke[p.ThreadResult](t, task, "thread/start", p.ThreadStartParams{RequestKey: "thread", Workspace: ws, Attendance: surface}).Thread
				id := invoke[p.TurnResult](t, task, "turn/start", p.TurnStartParams{Thread: th.ID, RequestKey: "turn", Text: "fixture", Loop: p.LoopRequest{Version: 1}}).Turn.ID
				var got p.TurnReceipt
				screen.call(t, "receipt", p.TurnReceiptMethod, p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve}, &got)
				screen.trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
				names := []string{string(id), "fixture-run", string(th.ID), "fixture-thread"}
				if kind == "failed" {
					if got.Outcome != p.RunFailed || got.Reason != "bad_request" || got.Progress == nil || got.Hold != nil {
						t.Fatal(got)
					}
				} else {
					if got.Outcome != p.RunNeedsOwner || got.Hold == nil || got.Cut != got.Hold.Revision {
						t.Fatal(got)
					}
					verifyOriginal(t, filepath.Join(ws, "existing"), "fixture")
					names = append(names, got.Hold.ID, "effect-fixture", got.Hold.SHA256, strings.Repeat("1", 64), got.Hold.Deadline.Format(time.RFC3339Nano), "2026-01-01T12:00:00Z")
				}
				data := strings.NewReplacer(names...).Replace(screen.trace.String())
				file := filepath.Join("../../../protocol/testdata/flows", "gate-receipt-"+string(surface)+"-"+kind+".jsonl")
				if os.Getenv("BIV_GATE_RECORDINGS_UPDATE") == "1" {
					if err := os.WriteFile(file, []byte(data), 0644); err != nil {
						t.Fatal(err)
					}
				}
				raw, err := os.ReadFile(file)
				if err != nil || string(raw) != data {
					t.Fatalf("receipt recording differs: %s (%v)", file, err)
				}
			})
		}
	}
}
