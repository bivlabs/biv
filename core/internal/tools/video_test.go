package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/videolook"
)

type videoSeen struct {
	calls  int
	data   string
	hint   string
	start  *float64
	answer videolook.Look
}

func (s *videoSeen) reader(_ context.Context, r videolook.Request) (videolook.Look, error) {
	s.calls++
	data, err := io.ReadAll(r.File)
	if err != nil {
		return videolook.Look{}, err
	}
	s.data, s.hint, s.start = string(data), r.Type, r.Start
	return s.answer, nil
}

func videoWorkspace(t *testing.T) string {
	t.Helper()
	workspace := t.TempDir()
	for name, data := range map[string]string{"clip.mov": "movie bytes", "talk.webm": "web movie", "secret/clip.mp4": "secret"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(workspace, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(workspace, "folder.mov"), 0o700); err != nil {
		t.Fatal(err)
	}
	return workspace
}

func videoCall(t *testing.T, e tools.Executor, arguments string) (string, error) {
	t.Helper()
	return tools.BoundWorkspaceForTest(t, e).Execute(t.Context(), provider.ToolCall{ID: "look", Name: "look_at_video", Arguments: json.RawMessage(arguments)})
}

func TestLookAtVideoIsOfferedOnLoopRunsOnly(t *testing.T) {
	workspace := videoWorkspace(t)
	for _, loop := range []bool{false, true} {
		defs := tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: workspace, LoopTools: loop}).Definitions()
		if offered := slices.ContainsFunc(defs, func(d provider.Tool) bool { return d.Name == "look_at_video" }); offered != loop {
			t.Fatalf("loop %t: offered %t", loop, offered)
		}
	}
}

func TestLookAtVideoAttachesTheSheetsAndListsTheTimes(t *testing.T) {
	workspace := videoWorkspace(t)
	seen := &videoSeen{answer: videolook.Look{Kind: videolook.OK, Duration: 125, Times: []float64{2.5, 64.25, 122},
		Sheets: [][]byte{[]byte("sheet one")}}}
	var attached []documents.Picture
	e := tools.Executor{Workspace: workspace, LoopTools: true, VideoReader: seen.reader,
		Pictures: func(_ string, pictures []documents.Picture) error { attached = pictures; return nil }}
	out, err := videoCall(t, e, `{"path":"clip.mov","start_seconds":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if seen.calls != 1 || seen.data != "movie bytes" || seen.hint != "mov" || seen.start == nil || *seen.start != 2 {
		t.Fatalf("the reader got %+v", seen)
	}
	if len(attached) != 1 || attached[0].MediaType != "image/jpeg" || string(attached[0].Data) != "sheet one" {
		t.Fatalf("attached %+v", attached)
	}
	var result struct {
		Duration string `json:"duration"`
		Moments  []struct {
			Picture, Place int
			At             string
			Seconds        float64
		} `json:"moments"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.Duration != "2:05.0" || len(result.Moments) != 3 || result.Moments[1].At != "1:04.2" || result.Moments[1].Seconds != 64.25 ||
		result.Moments[2].Picture != 1 || result.Moments[2].Place != 3 {
		t.Fatalf("result %s", out)
	}
}

func TestLookAtVideoRefusesWithAMachineReadKind(t *testing.T) {
	workspace := videoWorkspace(t)
	for _, kind := range []videolook.Kind{videolook.UnsupportedFormat, videolook.Damaged, videolook.Protected, videolook.NoVideo,
		videolook.OutsideClip, videolook.TooSlow, videolook.ReaderFailed, videolook.ReaderMissing} {
		seen := &videoSeen{answer: videolook.Look{Kind: kind}}
		pictures := 0
		e := tools.Executor{Workspace: workspace, LoopTools: true, VideoReader: seen.reader,
			Pictures: func(string, []documents.Picture) error { pictures++; return nil }}
		if _, err := videoCall(t, e, `{"path":"clip.mov"}`); err == nil || !strings.Contains(err.Error(), "look_at_video "+string(kind)+":") || pictures != 0 {
			t.Fatalf("%s: %v, %d pictures", kind, err, pictures)
		}
	}
	if _, err := videoCall(t, tools.Executor{Workspace: workspace, LoopTools: true}, `{"path":"clip.mov"}`); err == nil ||
		!strings.Contains(err.Error(), "look_at_video "+string(videolook.ReaderMissing)+":") {
		t.Fatalf("no reader: %v", err)
	}
}

func TestLookAtVideoStartsNoReaderForWhatItMustNotRead(t *testing.T) {
	workspace := videoWorkspace(t)
	seen := &videoSeen{answer: videolook.Look{Kind: videolook.Damaged}}
	e := tools.Executor{Workspace: workspace, LoopTools: true, VideoReader: seen.reader, Protected: []string{filepath.Join(workspace, "secret")}}
	for arguments, unsupported := range map[string]bool{
		`{"path":"talk.webm"}`:                                     true,
		`{"path":"../clip.mov"}`:                                   false,
		`{"path":"folder.mov"}`:                                    false,
		`{"path":"missing.mov"}`:                                   false,
		`{"path":"secret/clip.mp4"}`:                               false,
		`{"path":"clip.mov","start_seconds":5,"end_seconds":5}`:    false,
		`{"path":"clip.mov","from":"/etc/hosts"}`:                  false,
		`{"path":"clip.mov","start_seconds":9,"end_seconds":"10"}`: false,
	} {
		_, err := videoCall(t, e, arguments)
		if err == nil || strings.Contains(err.Error(), string(videolook.UnsupportedFormat)) != unsupported {
			t.Fatalf("%s: %v", arguments, err)
		}
	}
	if seen.calls != 0 {
		t.Fatalf("a reader was started %d times", seen.calls)
	}
	for _, arguments := range []string{
		`{"path":"clip.mov","start_seconds":5,"end_seconds":5}`,
		`{"path":"clip.mov","start_seconds":-1}`,
		`{"path":"clip.mov","end_seconds":0}`,
		`{"path":"clip.mov","end_seconds":-3}`,
	} {
		if _, err := videoCall(t, e, arguments); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s: %v", arguments, err)
		}
	}
	if seen.calls != 0 {
		t.Fatalf("a reader was started for a range the model must correct")
	}
}
