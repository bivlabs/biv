package rpc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecordedError(t *testing.T) {
	dir := recordingDir(t)
	vault := &recordingVault{provider.Credential{Mode: provider.OAuth, AccessToken: "fixture"}}
	ac := access.Config{Vault: vault, Directory: filepath.Join(dir, "auth-control")}
	auth, err := accessfixture.Open(t, t.Context(), ac)
	if err != nil {
		t.Fatal(err)
	}
	var creds core.Credentials = auth
	if bin := os.Getenv(activeBinary); bin != "" {
		if err := auth.Close(); err != nil {
			t.Fatal(err)
		}
		db := activefixture.Database(t, dir, bin)
		auth, err = access.OpenSQL(t.Context(), db, ac)
		if err != nil {
			t.Fatal(err)
		}
		creds = activeRecordingAccess{auth, db}
	}
	t.Cleanup(func() {
		if err := auth.Close(); err != nil {
			t.Error(err)
		}
	})
	model := streamingFunc{fn: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "Indexed."}, nil
	}}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var r recording
	if !t.Run("completed-history", func(t *testing.T) {
		r.flowServer = bootRecording(t, dir, model, creds)
		r.ws = ws
		r.seed(t, "Book index", true)
	}) {
		return
	}
	if _, err := auth.Change(t.Context(), access.ChangeInput{Provider: provider.OpenAI, Mode: provider.OAuth,
		RequestID: "sign-out", Operation: access.Delete, ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	exporting := make(chan struct{})
	r.flowServer = bootRecording(t, dir, model, creds, flowSettings{lang: present.English, ops: func(s *service.Threads) {
		s.ExportCheckpoint = func(ctx context.Context) error {
			close(exporting)
			<-ctx.Done()
			return ctx.Err()
		}
	}})
	log, err := os.OpenFile(filepath.Join(dir, "runs", string(r.turn)+".jsonl"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	var first [1]byte
	if _, err := log.ReadAt(first[:], 0); err != nil {
		t.Fatal(err)
	}
	r.before = func(s flowStep) {
		if s.Msg.Method == "thread/list" {
			if _, err := log.WriteAt([]byte{'!'}, 0); err != nil {
				t.Fatal(err)
			}
		}
		if s.Msg.Method == "request/cancel" {
			if err := waitGate(r.ctx, exporting); err != nil {
				t.Fatal("export never reached its first formatted batch", err)
			}
		}
	}
	r.after = func(s flowStep, m p.Message) {
		if s.Dir == "to_screen" && m.ID == "3" {
			if _, err := log.WriteAt(first[:], 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.run(t, "error")
	if runs := r.engine.List(); len(runs) != 1 || runs[0].State != "completed" {
		t.Fatal("export cancellation or rejected admission changed the run")
	}
}
