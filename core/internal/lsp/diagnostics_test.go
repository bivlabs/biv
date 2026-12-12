package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestDiagnosticsBindURIAndVersionAndPreserveRealEmptyArrays(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		source  string
		status  string
		current bool
	}{
		{"push", "push", "matched", true},
		{"unversioned", "push", "unversioned", false},
		{"pull", "pull", "matched", true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := startFixture(t, tc.mode)
			for version := 1; version <= 2; version++ {
				result, err := f.m.Query(boundedTestContext(t), f.server.ID,
					QueryRequest{Method: "diagnostics", Path: "main.go"})
				if err != nil || result.Current != tc.current || result.Source != tc.source ||
					result.VersionStatus != tc.status || result.DocumentVersion != version {
					t.Fatalf("diagnostic binding: %+v %v", result, err)
				}
				if !bytes.Contains(result.Message, []byte("9007199254740993123")) ||
					!bytes.Contains(result.Payload, []byte("[]")) ||
					bytes.Contains(result.Payload, []byte("old version")) ||
					bytes.Contains(result.Payload, []byte("wrong URI")) {
					t.Fatalf("native empty diagnostics lost: %s", result.Payload)
				}
				if tc.mode == "push" && version == 1 {
					result.Message[0], result.Payload[0] = 'x', 'x'
					cached, err := f.m.Query(boundedTestContext(t), f.server.ID,
						QueryRequest{Method: "diagnostics", Path: "main.go"})
					if err != nil || !cached.Current || cached.DocumentVersion != 1 ||
						!json.Valid(cached.Message) || !json.Valid(cached.Payload) {
						t.Fatalf("caller mutated cached diagnostics: %+v %v", cached, err)
					}
				}
				writeTestDocument(t, f.dir, originalText+"changed")
			}
		})
	}
}

func TestOldPushVersionDoesNotSatisfyQuery(t *testing.T) {
	f := startFixture(t, "stale")
	ctx, cancel := context.WithCancel(boundedTestContext(t))
	defer cancel()
	type outcome struct {
		result Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := f.m.Query(ctx, f.server.ID, QueryRequest{Method: "diagnostics", Path: "main.go"})
		done <- outcome{result, err}
	}()
	if event := controlEvent(t, f.control); event != "published" {
		t.Fatal(event)
	}
	cancel()
	got := <-done
	if !errors.Is(got.err, context.Canceled) || got.result.Current ||
		got.result.VersionStatus != "stale" ||
		!bytes.Contains(got.result.Payload, []byte("old version")) {
		t.Fatalf("old version completed query: %+v %v", got.result, got.err)
	}
}

func TestPullUnchangedWithoutPreviousResultIDIsRejected(t *testing.T) {
	f := startFixture(t, "pull-unchanged")
	result, err := f.m.Query(boundedTestContext(t), f.server.ID,
		QueryRequest{Method: "diagnostics", Path: "main.go"})
	if !errors.Is(err, ErrProtocol) || result.Current || !bytes.Contains(result.Payload, []byte(`"unchanged"`)) {
		t.Fatalf("invented full report: %+v %v", result, err)
	}
}

func TestObservedDocumentDriftInvalidatesResponse(t *testing.T) {
	f := startFixture(t, "drift")
	type outcome struct {
		result Result
		err    error
	}
	ctx := boundedTestContext(t)
	done := make(chan outcome, 1)
	go func() {
		result, err := f.m.Query(ctx, f.server.ID, definitionRequest())
		done <- outcome{result, err}
	}()
	if event := controlEvent(t, f.control); event != "request" {
		t.Fatal(event)
	}
	writeTestDocument(t, f.dir, "a😀changed")
	continueHelper(t, f.control)
	got := <-done
	if got.err != nil || got.result.Current || got.result.VersionStatus != "stale" ||
		got.result.DocumentSHA256 == got.result.AfterSHA256 || got.result.AfterSHA256 == "" {
		t.Fatalf("file drift not reported: %+v %v", got.result, got.err)
	}
}
