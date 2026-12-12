//go:build gpt_live

package core_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type nativeEvalGradeReport struct {
	ScopeViolations []string             `json:"scope_violations"`
	Public          nativeEvalTestReport `json:"public"`
	External        nativeEvalTestReport `json:"external"`
	ChecksPassed    bool                 `json:"checks_passed"`
	VisualReview    string               `json:"visual_review"`
	SourceReview    string               `json:"source_review"`
}

func nativeEvalGrade(t *testing.T, value nativeEvalCase, workspace, output string, before map[string]string) nativeEvalGradeReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	result := nativeEvalGradeReport{VisualReview: "not_applicable", SourceReview: "not_applicable"}
	after, err := nativeEvalHashes(workspace)
	if err != nil {
		t.Fatal(err)
	}
	result.ScopeViolations = nativeEvalScope(value, before, after)
	grade := filepath.Join(output, "grader")
	if err := nativeEvalCopy(ctx, workspace, grade); err != nil {
		t.Fatal(err)
	}
	result.Public, err = nativeEvalGoTest(ctx, grade)
	if err != nil {
		t.Fatal(err)
	}
	oracle, err := os.ReadFile(filepath.Join("testdata/native-eval-v1", value.ID, "oracle_test.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(grade, "external_contract_test.go"), oracle, 0600); err != nil {
		t.Fatal(err)
	}
	result.External, err = nativeEvalGoTest(ctx, grade)
	if err != nil {
		t.Fatal(err)
	}
	result.ChecksPassed = result.Public.ExitCode == 0 && result.External.ExitCode == 0 && len(result.ScopeViolations) == 0
	if value.HistorySeed != "" {
		result.SourceReview = "pending_original_event_citation_review"
	}
	if len(value.VisualWidths) != 0 {
		result.VisualReview = "pending_render_and_direct_inspection"
		driver := filepath.Join(grade, "cmd", "native-eval-render")
		if err := os.MkdirAll(driver, 0700); err != nil {
			t.Fatal(err)
		}
		source := `package main
import ("fmt"; contact "example.test/contact")
func main() { fmt.Print(contact.RenderContactForm("입력한 이메일 주소를 다시 확인해주세요. 이 안내 문장은 좁은 화면에서도 폼 바깥으로 넘치지 않고 읽을 수 있어야 합니다. 저장하기 전에 이름과 이메일을 확인해주세요.")) }
`
		if err := os.WriteFile(filepath.Join(driver, "main.go"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		command := exec.CommandContext(ctx, "go", "run", "./cmd/native-eval-render")
		command.Dir = grade
		command.Env = nativeEvalEnvironment()
		var stdout, stderr nativeEvalOutput
		command.Stdout, command.Stderr = &stdout, &stderr
		if err := command.Run(); err != nil || stdout.truncated || stderr.truncated {
			result.VisualReview = fmt.Sprintf("render_failed: %v; %s", err, stderr.buffer.String())
		} else if err := os.WriteFile(filepath.Join(output, "render.html"), stdout.buffer.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return result
}
