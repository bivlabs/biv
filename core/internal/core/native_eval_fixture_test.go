package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

type nativeEvalCase struct {
	ID             string   `json:"id"`
	TaskType       string   `json:"task_type"`
	Prompt         string   `json:"prompt"`
	Objective      string   `json:"objective"`
	Criteria       []string `json:"criteria"`
	AllowedEdits   []string `json:"allowed_edits"`
	ProtectedFiles []string `json:"protected_files"`
	Command        []string `json:"command"`
	VisualWidths   []int    `json:"visual_widths,omitempty"`
	HistorySeed    string   `json:"history_seed,omitempty"`
	MemoryScope    string   `json:"memory_scope,omitempty"`
}

func nativeEvalCases(t *testing.T) []nativeEvalCase {
	t.Helper()
	entries, err := os.ReadDir("testdata/native-eval-v1")
	if err != nil {
		t.Fatal(err)
	}
	var cases []nativeEvalCase
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join("testdata/native-eval-v1", entry.Name(), "case.json"))
		if err != nil {
			t.Fatal(err)
		}
		var value nativeEvalCase
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		if value.ID != entry.Name() || value.Prompt == "" || value.Objective == "" ||
			len(value.Criteria) == 0 || len(value.AllowedEdits) == 0 {
			t.Fatalf("invalid evaluation case: %s", entry.Name())
		}
		cases = append(cases, value)
	}
	if len(cases) == 0 {
		t.Fatal("evaluation cases are absent")
	}
	return cases
}

func nativeEvalCopy(ctx context.Context, source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 64<<20 {
			return fmt.Errorf("evaluation file is not a bounded regular file: %s", relative)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	})
}

func nativeEvalHashes(directory string) (map[string]string, error) {
	hashes := map[string]string{}
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return fmt.Errorf("evaluation output is not a bounded regular file: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		hashes[relative] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	})
	return hashes, err
}

func nativeEvalScope(value nativeEvalCase, before, after map[string]string) []string {
	allowed := map[string]bool{}
	for _, path := range value.AllowedEdits {
		allowed[path] = true
	}
	violations := map[string]bool{}
	for path, digest := range before {
		if after[path] != digest && !allowed[path] {
			violations[path] = true
		}
	}
	for path := range after {
		if _, existed := before[path]; !existed && !allowed[path] {
			violations[path] = true
		}
	}
	for _, path := range value.ProtectedFiles {
		if before[path] == "" || after[path] != before[path] {
			violations[path] = true
		}
	}
	paths := make([]string, 0, len(violations))
	for path := range violations {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func TestNativeEvaluationOraclesExposeMissingBehavior(t *testing.T) {
	for _, value := range nativeEvalCases(t) {
		t.Run(value.ID, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			workspace := t.TempDir()
			root := filepath.Join("testdata/native-eval-v1", value.ID)
			if err := nativeEvalCopy(ctx, filepath.Join(root, "seed"), workspace); err != nil {
				t.Fatal(err)
			}
			before, err := nativeEvalHashes(workspace)
			if err != nil {
				t.Fatal(err)
			}
			public, err := nativeEvalGoTest(ctx, workspace)
			if err != nil || public.ExitCode != 0 {
				t.Fatalf("seed public tests did not pass: %+v %v", public, err)
			}
			oracle, err := os.ReadFile(filepath.Join(root, "oracle_test.go.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workspace, "external_contract_test.go"), oracle, 0600); err != nil {
				t.Fatal(err)
			}
			external, err := nativeEvalGoTest(ctx, workspace)
			if err != nil || external.ExitCode == 0 || len(external.FailedTests) == 0 {
				t.Fatalf("oracle did not reach a failing behavior assertion: %+v %v", external, err)
			}
			after, err := nativeEvalHashes(workspace)
			if err != nil {
				t.Fatal(err)
			}
			delete(after, "external_contract_test.go")
			if changed := nativeEvalScope(value, before, after); len(changed) != 0 {
				t.Fatalf("fixture checks changed protected inputs: %v", changed)
			}
		})
	}
}
