package processes_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
)

const (
	v1RecordsProcesses       = "../testdata/v1records/processes"
	v1RecordsProcessesGolden = "../testdata/v1records/processes.golden.json"
	v1RecordsWorkspace       = "/private/tmp/biv-v1records/work"
	v1RecordsSecret          = "v1-secret"
)

type v1RecordsEvent processes.Event

type v1RecordsProcess struct {
	SHA256  string           `json:"journal_sha256"`
	Process processes.Record `json:"process"`
	Kinds   []string         `json:"kinds"`
	Secret  string           `json:"secret_state"`
}

func TestV1RecordsProcessJournalRereads(t *testing.T) {
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		v1RecordsWriteProcess(t)
	}
	first := v1RecordsReadProcesses(t, false)
	got, err := json.MarshalIndent(first, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		if err := os.WriteFile(v1RecordsProcessesGolden, got, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(v1RecordsProcessesGolden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the version-1 process journal reads differently from %s", v1RecordsProcessesGolden)
	}
	if second := v1RecordsReadProcesses(t, true); !reflect.DeepEqual(first, second) {
		t.Fatalf("the re-encoded process journal reads differently:\n%+v\n%+v", first, second)
	}
}

func v1RecordsReadProcesses(t *testing.T, recode bool) []v1RecordsProcess {
	t.Helper()
	dir := t.TempDir()
	files, err := filepath.Glob(filepath.Join(v1RecordsProcesses, "*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no process journal: %v", err)
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var out []byte
		for _, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
			var plain v1RecordsEvent
			if err := json.Unmarshal(line, &plain); err != nil {
				t.Fatal(err)
			}
			again, err := json.Marshal(plain)
			if err != nil || !bytes.Equal(again, line) {
				t.Fatalf("%s: today's schema re-encodes a line differently: %v\n%s\n%s", filepath.Base(path), err, again, line)
			}
			if recode {
				line = again
			}
			out = append(append(out, line...), '\n')
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(path)), out, 0600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := processes.New(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	var list []v1RecordsProcess
	for _, record := range m.List() {
		view, _, err := m.Snapshot(record.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, record.ID+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		p := v1RecordsProcess{SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Process: view.Process}
		for _, event := range view.Events {
			p.Kinds = append(p.Kinds, event.Kind)
		}
		if receipt, err := m.SecretReceipt(record.ID, v1RecordsSecret); err == nil && receipt.Secret != nil {
			p.Secret = receipt.Secret.State
		}
		list = append(list, p)
	}
	return list
}

func v1RecordsWriteProcess(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	if err := os.MkdirAll(v1RecordsWorkspace, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(filepath.Dir(v1RecordsWorkspace)); err != nil {
			t.Error(err)
		}
	})
	dir := t.TempDir()
	m, err := processes.New(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	owner := processes.Owner{RunID: "v1-run", SessionID: "v1-session", Workspace: v1RecordsWorkspace}
	record, err := m.Start(t.Context(), owner, processes.Start{RequestID: "v1-process", PTY: true, Cols: 80, Rows: 24, Timeout: 30,
		Argv: []string{"/bin/sh", "-c", `stty -echo; printf 'Password: '; read secret; stty echo; echo; echo done`}})
	if err != nil {
		t.Fatal(err)
	}
	observe(t, m, record.ID, func(v processes.View) bool { return bytes.HasSuffix(output(v), []byte("Password: ")) })
	prompt, err := m.SecretPrompt(t.Context(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	value := "fixture" + "-private-value"
	if _, err := m.SendSecret(t.Context(), record.ID, processes.SecretInput{RequestID: v1RecordsSecret, PromptID: prompt.ID,
		Sequence: prompt.Sequence, SHA256: prompt.SHA256, Data: []byte(value)}); err != nil {
		t.Fatal(err)
	}
	observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, record.ID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(value)) {
		t.Fatal("the private value reached the journal")
	}
	if err := os.RemoveAll(v1RecordsProcesses); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v1RecordsProcesses, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1RecordsProcesses, record.ID+".jsonl"), data, 0644); err != nil {
		t.Fatal(err)
	}
}
