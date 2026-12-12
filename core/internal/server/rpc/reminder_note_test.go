package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/protocolschema"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestThreadRemindersIsOfferedOnlyWithAStore(t *testing.T) {
	done := viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}}
	for _, withStore := range []bool{false, true} {
		t.Run(map[bool]string{false: "without", true: "with"}[withStore], func(t *testing.T) {
			f := engineViewConfig(t, done, core.Config{Directory: t.TempDir()})
			ops := service.NewThreads(f.engine, present.English)
			if withStore {
				store, err := reminders.Open(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := store.Close(); err != nil {
						t.Error(err)
					}
				})
				ops.Reminders = store
			}
			if err := RegisterThreads(f.server, f.view, ops); err != nil {
				t.Fatal(err)
			}
			if (f.server.methods[p.ThreadRemindersMethod] != nil) != withStore {
				t.Fatalf("store %v: registered %v", withStore, f.server.methods[p.ThreadRemindersMethod] != nil)
			}
			if !withStore {
				return
			}
			peer := f.dial(t, nil)
			thread := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{Workspace: f.workspace, RequestKey: "k"}).Thread
			got := invoke[json.RawMessage](t, peer, p.ThreadRemindersMethod, p.ThreadRemindersParams{Thread: thread.ID})
			if err := protocolschema.Validate(p.ThreadRemindersMethod, "result", got); err != nil {
				t.Fatalf("result %s does not match its schema: %v", got, err)
			}
			var result p.ThreadRemindersResult
			if err := json.Unmarshal(got, &result); err != nil || result.Fired == nil || len(result.Fired) != 0 || result.Through.IsZero() {
				t.Fatalf("an empty conversation answered %s (%v)", got, err)
			}
		})
	}
}
