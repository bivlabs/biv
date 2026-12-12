package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/evidence"
)

func TestEvidenceManifestToolPagesOriginalSourceAndPreservesAuthority(t *testing.T) {
	e := quarantineToolEngine(t)
	source := quarantineRun(t, e, "manifest-source", t.TempDir())
	scope, err := evidence.Resolve(evidence.Scope{Paths: []string{"."}, GraphPlan: &evidence.GraphPlan{RequiredInputs: []string{}}}, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	source.Request.Evidence = &scope
	for i := range 300 {
		if err := os.WriteFile(filepath.Join(source.Request.Workspace, fmt.Sprintf("file-%03d", i)), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	observed, err := captureWorkspace(t.Context(), e.config.Directory, source.Request, true)
	if err != nil || !observed.Complete || observed.Manifest == nil {
		t.Fatalf("manifest capture failed: %+v %v", observed, err)
	}
	j := e.runs[source.ID].journal
	if err := j.append(Event{Kind: "workspace_baseline", Workspace: &observed}); err != nil {
		t.Fatal(err)
	}
	at := j.run.Sequence
	if err := os.WriteFile(filepath.Join(source.Request.Workspace, "file-299"), []byte("new live bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	executor := testRunBinding(t, e, source)
	query := map[string]any{"source": "current", "sequence": at, "sha256": observed.Manifest.SHA256, "limit": 256}
	var first, last ManifestPage
	raw, err := executor.Execute(t.Context(), commandCall(t, "read_evidence_manifest", query))
	if err != nil || json.Unmarshal([]byte(raw), &first) != nil || first.EOF || len(first.Entries) != 256 {
		t.Fatalf("first manifest page: %s %v", raw, err)
	}
	query["offset"] = first.Next
	raw, err = executor.Execute(t.Context(), commandCall(t, "read_evidence_manifest", query))
	if err != nil || json.Unmarshal([]byte(raw), &last) != nil || !last.EOF || first.Next+len(last.Entries) != observed.Manifest.Count ||
		!slices.ContainsFunc(last.Entries, func(entry evidence.Entry) bool {
			return entry.Path == "file-299" && entry.SHA256 == fmt.Sprintf("%x", sha256.Sum256([]byte("original")))
		}) {
		t.Fatalf("later page lost the immutable source: %s %v", raw, err)
	}
	reader := quarantineRun(t, e, "manifest-reader", source.Request.Workspace)
	reader.Request.SourceRunID, reader.Request.SourceSequence = source.ID, at
	query["source"] = "selected"
	selected := testRunBinding(t, e, reader)
	if _, err := selected.Execute(t.Context(), commandCall(t, "read_evidence_manifest", query)); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []string{"prefix", "workspace", "digest", "legacy"} {
		t.Run(mutation, func(t *testing.T) {
			altered := reader
			q := map[string]any{"source": "selected", "sequence": at, "sha256": observed.Manifest.SHA256}
			switch mutation {
			case "prefix":
				altered.Request.SourceSequence = at - 1
			case "workspace":
				altered.Request.Workspace = t.TempDir()
			case "digest":
				q["sha256"] = strings.Repeat("0", 64)
			case "legacy":
				q["sequence"] = 1
			}
			if _, err := testRunBinding(t, e, altered).Execute(t.Context(), commandCall(t, "read_evidence_manifest", q)); err == nil {
				t.Fatal("manifest read crossed its source boundary")
			}
		})
	}
	if err := j.append(Event{Kind: "redacted", Redaction: &EventRedaction{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := selected.Execute(t.Context(), commandCall(t, "read_evidence_manifest", query)); err == nil {
		t.Fatal("manifest resurrected redacted source data")
	}
}
