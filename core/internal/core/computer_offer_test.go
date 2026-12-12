package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/provider"
)

type computerOfferNoProgram struct{}

func (computerOfferNoProgram) Ensure(context.Context) (*desktop.Client, error) {
	return nil, errors.New("unexpected computer program request")
}

func TestComputerOffer(t *testing.T) {
	for _, mode := range []string{"loop", "non-loop", "unattended", "agent"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var offered []provider.Tool
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				for _, d := range in.Tools {
					if strings.HasPrefix(d.Name, "computer_") {
						offered = append(offered, d)
					}
				}
				return provider.Turn{Text: "done"}, nil
			}}
			e, err := newTestEngine(t, ctx, fixtureConfig(t, core.Config{Directory: t.TempDir(), Credentials: credentials{}, Helper: computerOfferNoProgram{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}))
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			q := request(t)
			if mode != "non-loop" {
				q.Loop.Version = 1
			}
			q.Unattended, q.AgentClient = mode == "unattended", mode == "agent"
			if r := offerRun(t, e, q); r.State != core.Completed {
				t.Fatal(r.Error)
			}
			if mode != "loop" {
				if len(offered) != 0 {
					t.Fatal(offered)
				}
				return
			}
			if len(offered) != 3 {
				t.Fatalf("computer offer: %v", offered)
			}
			body, err := json.Marshal(offered)
			if err != nil {
				t.Fatal(err)
			}
			characterizationGolden(t, "computer/loop.json", append(body, '\n'))
		})
	}
}

func TestComputerLatchClearedByFreshInteractiveTurnNotReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) { return provider.Turn{Text: "done"}, nil }}
	e, err := newTestEngine(t, ctx, fixtureConfig(t, core.Config{Directory: dir, Credentials: credentials{}, Helper: computerOfferNoProgram{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	q := request(t)
	q.Loop.Version = 1
	first := offerRun(t, e, q)
	marker := filepath.Join(dir, "helper", "stopped")
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	stop := func() {
		if err := os.WriteFile(marker, []byte(first.SessionID), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	q.SessionID, q.RequestID = first.SessionID, "unmarked-followup"
	if r := offerRun(t, e, q); r.State != core.Completed {
		t.Fatal(r.Error)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("follow-up cleared the stop", err)
	}
	nonLoop := q
	nonLoop.Loop, nonLoop.RequestID, nonLoop.OwnerInput = core.LoopRequest{}, "non-loop-user-turn", &core.OwnerInput{}
	if r := offerRun(t, e, nonLoop); r.State != core.Completed {
		t.Fatal(r.Error)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("non-loop user turn cleared the stop", err)
	}
	q.RequestID = "fresh-user-turn"
	admitted := core.WithMutation(ctx, core.MutationRecord{Key: q.RequestID, Digest: strings.Repeat("a", 64)}, func(_ context.Context, f func() error) error { return f() })
	run, err := e.Submit(admitted, q)
	if err != nil {
		t.Fatal(err)
	}
	if r := completed(t, e, run.ID); r.State != core.Completed {
		t.Fatal(r.Error)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("turn/start left the stop", err)
	}
	stop()
	if _, err = e.Submit(admitted, q); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("idempotent replay cleared a later stop", err)
	}
}
