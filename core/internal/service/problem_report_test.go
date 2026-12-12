package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"github.com/bivlabs/biv/core/internal/vcs"
)

func problemReportSetup(t *testing.T, ctx context.Context) (diagnosticsFixture, string) {
	t.Helper()
	f := diagnosticsEngine(t, ctx)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return f, home
}

func problemReportSettle(t *testing.T, ctx context.Context, f diagnosticsFixture, key, prompt string) core.Run {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	r, err := core.ParseRequest(core.Request{RequestID: key, Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: prompt, Mode: "work", Workspace: ws, MaxTokens: 100, MaxTurns: 2, Timeout: 10})
	storagecheck.OK(t, err)
	run, err := f.e.Submit(ctx, r)
	storagecheck.OK(t, err)
	return f.settled(t, ctx, run.ID)
}

func problemReportNext(run core.Run) core.Run {
	return core.Run{ID: "next", SessionID: run.SessionID, SessionIndex: run.SessionIndex + 1,
		Request: core.Request{Workspace: run.Request.Workspace}}
}

func problemReportWrite(t *testing.T, ctx context.Context, f diagnosticsFixture, run core.Run, words string) (runtools.ProblemReportResult, []byte) {
	t.Helper()
	out, err := (&ProblemReports{Runs: f.e, Bodies: f.e.Diagnostics}).WriteProblemReport(ctx, problemReportNext(run), runtools.ProblemReportArgs{Words: words})
	storagecheck.OK(t, err)
	if filepath.Dir(out.File) != run.Request.Workspace || !strings.HasPrefix(filepath.Base(out.File), "biv-problem-report-") {
		t.Fatalf("file %q", out.File)
	}
	data, err := os.ReadFile(out.File)
	storagecheck.OK(t, err)
	return out, data
}

func problemReportField(data []byte, key, value string) bool {
	return bytes.Contains(data, []byte("\n"+key+": "+value+"\n"))
}

func TestProblemReportMasksEverySecret(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, home := problemReportSetup(t, ctx)
	secret := "ghp" + "_" + strings.Repeat("a1B2", 9)
	run := problemReportSettle(t, ctx, f, "masked", "fail with "+secret+" in "+home+"/shop")
	f.rewrite(t, f.ref(t, run.ID), func(r *diagnostics.Record) { r.Body = "seen " + secret + " in " + home })
	calls := f.calls.Load()
	words := "it broke in " + home + "/shop, key " + secret[:12] + "\n" + secret[12:] + " and again " + secret
	out, data := problemReportWrite(t, ctx, f, run, words)
	for _, absent := range []string{secret, secret[:12], secret[12:], home} {
		if bytes.Contains(data, []byte(absent)) {
			t.Fatalf("report holds %q:\n%s", absent, data)
		}
	}
	if !bytes.Contains(data, []byte("    fail with [secret] in ~/shop\n")) {
		t.Fatalf("request:\n%s", data)
	}
	if out.Masked.Secrets < 3 || out.Masked.HomePaths < 2 || out.Sent ||
		!problemReportField(data, "masked_secrets", strconv.Itoa(out.Masked.Secrets)) || !problemReportField(data, "sent", "false") {
		t.Fatalf("result %+v:\n%s", out, data)
	}
	if f.calls.Load() != calls {
		t.Fatalf("model calls %d, then %d", calls, f.calls.Load())
	}
}

func TestProblemReportNamesTheFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, _ := problemReportSetup(t, ctx)
	run := problemReportSettle(t, ctx, f, "failed", "fail plainly")
	if run.State != core.Failed || run.Failure == nil || run.Failure.Category == "" {
		t.Fatalf("run %s %+v", run.State, run.Failure)
	}
	out, data := problemReportWrite(t, ctx, f, run, "")
	if !out.FailureSeen || out.FailureCategory != run.Failure.Category || out.Turn != string(run.ID) || out.State != string(core.Failed) ||
		!problemReportField(data, "failure_seen", "true") || !problemReportField(data, "failure_category", run.Failure.Category) ||
		!problemReportField(data, "turn", string(run.ID)) {
		t.Fatalf("result %+v:\n%s", out, data)
	}
}

func TestProblemReportOfATurnThatEndedWell(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, _ := problemReportSetup(t, ctx)
	run := problemReportSettle(t, ctx, f, "fine", "all fine")
	if run.State != core.Completed {
		t.Fatalf("run %s", run.State)
	}
	out, data := problemReportWrite(t, ctx, f, run, "")
	if out.FailureSeen || out.FailureCategory != "" || out.State != string(core.Completed) ||
		!problemReportField(data, "failure_seen", "false") || !problemReportField(data, "state", string(core.Completed)) ||
		bytes.Contains(data, []byte("\nfailure_category:")) {
		t.Fatalf("result %+v:\n%s", out, data)
	}
}

func TestProblemReportStaysOutOfGit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, _ := problemReportSetup(t, ctx)
	run := problemReportSettle(t, ctx, f, "git", "fail in a repository")
	info := filepath.Join(run.Request.Workspace, ".git", "info")
	storagecheck.OK(t, os.MkdirAll(info, 0755))
	storagecheck.OK(t, os.WriteFile(filepath.Join(info, "exclude"), []byte("# own\n*.log"), 0644))
	problemReportWrite(t, ctx, f, run, "")
	problemReportWrite(t, ctx, f, run, "")
	data, err := os.ReadFile(filepath.Join(info, "exclude"))
	storagecheck.OK(t, err)
	if string(data) != "# own\n*.log\n"+vcs.ProblemReportPattern+"\n" {
		t.Fatalf("exclude file:\n%s", data)
	}
	if _, err := os.Lstat(filepath.Join(run.Request.Workspace, ".gitignore")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".gitignore written: %v", err)
	}
}

func TestProblemReportWritesANewPrivateFileEachTime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, _ := problemReportSetup(t, ctx)
	run := problemReportSettle(t, ctx, f, "twice", "fail twice")
	keep := filepath.Join(run.Request.Workspace, "biv-problem-report-keep.md")
	storagecheck.OK(t, os.WriteFile(keep, []byte("kept"), 0644))
	first, data := problemReportWrite(t, ctx, f, run, "")
	before := sha256.Sum256(data)
	second, _ := problemReportWrite(t, ctx, f, run, "")
	if first.File == second.File {
		t.Fatalf("both wrote %s", first.File)
	}
	again, err := os.ReadFile(first.File)
	storagecheck.OK(t, err)
	kept, err := os.ReadFile(keep)
	storagecheck.OK(t, err)
	if sha256.Sum256(again) != before || string(kept) != "kept" {
		t.Fatal("an earlier file changed")
	}
	for _, name := range []string{first.File, second.File} {
		info, err := os.Stat(name)
		storagecheck.OK(t, err)
		if info.Mode().Perm() != 0600 {
			t.Fatalf("%s mode %v", name, info.Mode())
		}
	}
	files, err := filepath.Glob(filepath.Join(run.Request.Workspace, "biv-problem-report-*.md"))
	storagecheck.OK(t, err)
	if len(files) != 3 {
		t.Fatalf("files %v", files)
	}
}

func TestProblemReportSpeaksTheTurnsLanguage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, _ := problemReportSetup(t, ctx)
	run := problemReportSettle(t, ctx, f, "spoken", "fail in words")
	reporter := &ProblemReports{Runs: f.e, Bodies: f.e.Diagnostics}
	rest := map[present.Lang][]string{}
	for _, lang := range []present.Lang{present.English, present.Korean} {
		next := problemReportNext(run)
		next.DisplayLanguage = string(lang)
		out, err := reporter.WriteProblemReport(ctx, next, runtools.ProblemReportArgs{})
		storagecheck.OK(t, err)
		data, err := os.ReadFile(out.File)
		storagecheck.OK(t, err)
		say := present.ProblemReportWords(lang)
		sentences := []string{"    " + say.Nothing, say.NoFailure, say.Bodies}
		var headings []string
		for line := range strings.SplitSeq(string(data), "\n") {
			switch {
			case strings.HasPrefix(line, "#"):
				headings = append(headings, line)
			case !slices.Contains(sentences, line):
				rest[lang] = append(rest[lang], line)
			}
		}
		want := []string{"# " + say.Title, "## " + say.Asked, "## " + say.Said, "## " + say.Did, "## " + say.Wrong, "## " + say.Saw, "## " + say.Input}
		if !slices.Equal(headings, want) || !bytes.Contains(data, []byte("\n    "+say.Nothing+"\n")) || !bytes.Contains(data, []byte("\n"+say.Bodies+"\n")) {
			t.Fatalf("%s headings %q:\n%s", lang, headings, data)
		}
	}
	if present.ProblemReportWords(present.English).Title == present.ProblemReportWords(present.Korean).Title {
		t.Fatal("the two languages share a title")
	}
	if !slices.Equal(rest[present.English], rest[present.Korean]) || !slices.Contains(rest[present.Korean], "failure_seen: true") {
		t.Fatalf("machine lines differ:\n%q\n%q", rest[present.English], rest[present.Korean])
	}
}

func TestProblemReportWithNothingToReport(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, _ := problemReportSetup(t, ctx)
	run := problemReportSettle(t, ctx, f, "other", "fail elsewhere")
	first := core.Run{ID: "first", SessionID: "a-new-conversation", SessionIndex: 1, Request: core.Request{Workspace: run.Request.Workspace}}
	out, err := (&ProblemReports{Runs: f.e, Bodies: f.e.Diagnostics}).WriteProblemReport(ctx, first, runtools.ProblemReportArgs{})
	storagecheck.OK(t, err)
	files, err := os.ReadDir(run.Request.Workspace)
	storagecheck.OK(t, err)
	if out.Refused != runtools.ProblemReportNothing || out.File != "" || len(files) != 0 {
		t.Fatalf("result %+v, files %v", out, files)
	}
}

func TestProblemReportReachesNothingOutside(t *testing.T) {
	var fields []string
	kind := reflect.TypeFor[ProblemReports]()
	for i := range kind.NumField() {
		fields = append(fields, kind.Field(i).Name+" "+kind.Field(i).Type.String())
	}
	var methods []string
	reader := reflect.TypeFor[problemReportRuns]()
	for i := range reader.NumMethod() {
		methods = append(methods, reader.Method(i).Name)
	}
	if !slices.Equal(fields, []string{"Runs service.problemReportRuns", "Bodies *diagnostics.Store"}) ||
		!slices.Equal(methods, []string{"EventBatch", "List", "Status"}) {
		t.Fatalf("fields %v, reader %v", fields, methods)
	}
	outward := []string{"net", "net/http", "net/rpc", "net/smtp", "os/exec", "crypto/tls", "syscall"}
	engine := []string{"provider", "client", "browser", "server", "desktop", "ext", "research"}
	for _, file := range []string{"problem_report.go", "turn_diagnostics.go", "../agent/runtools/problem_report.go"} {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		storagecheck.OK(t, err)
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			storagecheck.OK(t, err)
			bad := slices.Contains(outward, path)
			for _, name := range engine {
				inside := "github.com/bivlabs/biv/core/internal/" + name
				bad = bad || path == inside || strings.HasPrefix(path, inside+"/")
			}
			definition := file == "../agent/runtools/problem_report.go" && path == "github.com/bivlabs/biv/core/internal/provider"
			if bad && !definition {
				t.Errorf("%s imports %s", file, path)
			}
		}
	}
}
