package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

type picturesBackend struct {
	mu     sync.Mutex
	inputs []provider.Input
	script func(n int, in provider.Input) provider.Turn
}

func (b *picturesBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	b.mu.Lock()
	n := len(b.inputs)
	in.Messages, in.ImageData = slices.Clone(in.Messages), maps.Clone(in.ImageData)
	b.inputs = append(b.inputs, in)
	b.mu.Unlock()
	return b.script(n, in), nil
}

func (*picturesBackend) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}
func (*picturesBackend) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, provider.ErrInvalidInput
}
func (*picturesBackend) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
func (*picturesBackend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}

func (b *picturesBackend) seen() []provider.Input {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.inputs)
}

func picturesPNG(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	for x := range 5 {
		for y := range 3 {
			img.Set(x, y, color.NRGBA{R: shade, G: uint8(x * 40), B: uint8(y * 70), A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func picturesEngine(t *testing.T, b *picturesBackend, local *atomic.Bool) (*Engine, string) {
	t.Helper()
	return picturesRouteEngine(t, b, b, local)
}

func picturesRouteEngine(t *testing.T, b *picturesBackend, route provider.Backend, local *atomic.Bool) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{Directory: dir, Credentials: b, Backends: map[provider.Name]provider.Backend{provider.OpenAI: route}}
	if local != nil {
		cfg.PicturesLocal = local.Load
		cfg.SetPicturesLocal = func(_ context.Context, on bool) error { local.Store(on); return nil }
	}
	e, err := newTestEngine(t, t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	return e, dir
}

func picturesTurn(t *testing.T, e *Engine, q Request) (Run, []Event) {
	t.Helper()
	q, err := ParseRequest(q)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var events []Event
	var cursor uint64
	for {
		final, batch, changed, err := e.EventBatch(run.ID, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range batch {
			cursor = ev.Sequence
			events = append(events, ev)
		}
		if cursor < final.Sequence {
			continue
		}
		if final.State != Running {
			return final, events
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-changed:
		}
	}
}

func picturesKeptCount(events []Event) int {
	n := 0
	for _, ev := range events {
		if ev.Kind == "pictures_kept" && ev.PicturesKept != nil {
			n += ev.PicturesKept.Count
		}
	}
	return n
}

func picturesOffered(in provider.Input) bool {
	return slices.ContainsFunc(in.Tools, func(tool provider.Tool) bool { return tool.Name == runtools.PicturesLocalName })
}

func picturesFourPaths(t *testing.T, local *atomic.Bool) (*picturesBackend, Run, []Event, string, [][]byte) {
	t.Helper()
	workspace := projectLimitsWorkspace(t)
	attached, file, shot := picturesPNG(t, 11), picturesPNG(t, 97), picturesPNG(t, 203)
	if err := os.WriteFile(filepath.Join(workspace, "shot.png"), file, 0o600); err != nil {
		t.Fatal(err)
	}
	b := &picturesBackend{}
	e, dir := picturesEngine(t, b, local)
	ref, err := e.Images.PutScoped(t.Context(), workspace, "attached.png", attached)
	if err != nil {
		t.Fatal(err)
	}
	screen, err := e.Images.PutScoped(t.Context(), workspace, "screen.png", shot)
	if err != nil {
		t.Fatal(err)
	}
	b.script = func(n int, in provider.Input) provider.Turn {
		if n > 0 {
			return provider.Turn{Text: "Done."}
		}
		e.resultImages.put(RunID(in.RunID), "shot", []images.Ref{screen})
		return provider.Turn{ToolCalls: []provider.ToolCall{
			{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"shot.png"}`)},
			{ID: "shot", Name: "read_file", Arguments: json.RawMessage(`{"path":"notes.txt"}`)},
		}}
	}
	run, events := picturesTurn(t, e, Request{RequestID: "pictures", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "Look at these.", Mode: "work", Workspace: workspace, MaxTokens: 100, MaxTurns: 3, Timeout: 10, Images: []images.Ref{ref}})
	return b, run, events, dir, [][]byte{attached, file, shot}
}

func TestPicturesLocalWithholdsEveryPicture(t *testing.T) {
	local := new(atomic.Bool)
	local.Store(true)
	b, run, events, dir, pictures := picturesFourPaths(t, local)
	inputs := b.seen()
	if run.State != Completed || len(inputs) < 2 {
		t.Fatalf("run %s after %d model calls: %+v", run.State, len(inputs), run.Failure)
	}
	for i, in := range inputs {
		if len(in.ImageData) != 0 || picturesOffered(in) {
			t.Fatalf("call %d: %d pictures, offered=%t", i, len(in.ImageData), picturesOffered(in))
		}
		for _, m := range in.Messages {
			if len(m.Images)+len(m.ResultImages) != 0 {
				t.Fatalf("call %d kept a picture reference on a %s message", i, m.Role)
			}
		}
	}
	if got := picturesKeptCount(events); got != 3 {
		t.Fatalf("pictures_kept counted %d, want 3", got)
	}
	sent, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, "images")
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if path == store {
				return filepath.SkipDir
			}
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, picture := range pictures {
			if bytes.Contains(data, picture) || bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString(picture))) {
				t.Errorf("picture %d is in %s", i, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, picture := range pictures {
		if bytes.Contains(sent, []byte(base64.StdEncoding.EncodeToString(picture))) {
			t.Errorf("picture %d was sent", i)
		}
	}
}

func TestPicturesLocalOffSendsAsBefore(t *testing.T) {
	var sent [2][]provider.Input
	for i, local := range []*atomic.Bool{nil, new(atomic.Bool)} {
		b, run, events, _, pictures := picturesFourPaths(t, local)
		inputs := b.seen()
		if run.State != Completed || len(inputs) < 2 || picturesKeptCount(events) != 0 {
			t.Fatalf("setting %d: run %s after %d calls, kept %d", i, run.State, len(inputs), picturesKeptCount(events))
		}
		last := inputs[len(inputs)-1]
		for j, picture := range pictures {
			if !slices.ContainsFunc(slices.Collect(maps.Values(last.ImageData)), func(data []byte) bool { return bytes.Equal(data, picture) }) {
				t.Fatalf("setting %d: picture %d was not sent", i, j)
			}
		}
		sent[i] = inputs
	}
	if len(sent[0]) != len(sent[1]) {
		t.Fatalf("model calls %d and %d", len(sent[0]), len(sent[1]))
	}
	for i := range sent[0] {
		a, b := sent[0][i], sent[1][i]
		if !maps.EqualFunc(a.ImageData, b.ImageData, bytes.Equal) || len(a.Messages) != len(b.Messages) {
			t.Fatalf("call %d differs", i)
		}
		for j := range a.Messages {
			if a.Messages[j].Content != b.Messages[j].Content || !slices.Equal(a.Messages[j].Images, b.Messages[j].Images) ||
				!slices.Equal(a.Messages[j].ResultImages, b.Messages[j].ResultImages) {
				t.Fatalf("call %d message %d differs", i, j)
			}
		}
	}
}

type picturesCounter struct {
	*picturesBackend
	mu      sync.Mutex
	counted []provider.Input
}

func (*picturesCounter) TokenCounting(provider.AuthMode) provider.TokenCountKind {
	return provider.ProviderCount
}

func (c *picturesCounter) CountTokens(_ context.Context, in provider.Input) (provider.TokenCount, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	in.Messages, in.ImageData = slices.Clone(in.Messages), maps.Clone(in.ImageData)
	c.counted = append(c.counted, in)
	return provider.TokenCount{InputTokens: 10, Kind: provider.ProviderCount, Source: "fixture"}, nil
}

func TestPicturesLocalTokenCountSendsNoPicture(t *testing.T) {
	workspace := projectLimitsWorkspace(t)
	local := new(atomic.Bool)
	local.Store(true)
	b := &picturesBackend{script: func(int, provider.Input) provider.Turn { return provider.Turn{Text: "Done."} }}
	counter := &picturesCounter{picturesBackend: b}
	e, _ := picturesRouteEngine(t, b, counter, local)
	picture := picturesPNG(t, 151)
	ref, err := e.Images.PutScoped(t.Context(), workspace, "attached.png", picture)
	if err != nil {
		t.Fatal(err)
	}
	run, events := picturesTurn(t, e, Request{RequestID: "count", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "Look at this.", Mode: "work", Workspace: workspace, MaxTokens: 100, MaxTurns: 3, Timeout: 10,
		ContextWindowTokens: 100_000, Images: []images.Ref{ref}})
	counter.mu.Lock()
	counted := slices.Clone(counter.counted)
	counter.mu.Unlock()
	if run.State != Completed || len(counted) == 0 || len(b.seen()) == 0 {
		t.Fatalf("run %s after %d counts and %d model calls: %+v", run.State, len(counted), len(b.seen()), run.Failure)
	}
	for i, in := range counted {
		if len(in.ImageData) != 0 {
			t.Fatalf("count %d carried %d pictures", i, len(in.ImageData))
		}
		for _, m := range in.Messages {
			if len(m.Images)+len(m.ResultImages) != 0 {
				t.Fatalf("count %d kept a picture reference on a %s message", i, m.Role)
			}
		}
	}
	sent, err := json.Marshal(counted)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sent, []byte(base64.StdEncoding.EncodeToString(picture))) {
		t.Fatal("the picture was sent to be counted")
	}
	if got := picturesKeptCount(events); got != 1 {
		t.Fatalf("pictures_kept counted %d, want 1", got)
	}
}

type picturesHolder struct {
	*picturesBackend
	holds bool
}

func (h *picturesHolder) HoldsPictures(provider.Input) bool { return h.holds }

func TestPicturesLocalSaysOnceWhenTheRouteMayHoldEarlierPictures(t *testing.T) {
	for _, tc := range []struct {
		name         string
		local, holds bool
		want         int
	}{
		{"held", true, true, 1}, {"not held", true, false, 0}, {"sending", false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := projectLimitsWorkspace(t)
			local := new(atomic.Bool)
			local.Store(tc.local)
			b := &picturesBackend{script: func(n int, _ provider.Input) provider.Turn {
				if n == 0 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"notes.txt"}`)}}}
				}
				return provider.Turn{Text: "Done."}
			}}
			e, _ := picturesRouteEngine(t, b, &picturesHolder{picturesBackend: b, holds: tc.holds}, local)
			ref, err := e.Images.PutScoped(t.Context(), workspace, "attached.png", picturesPNG(t, 43))
			if err != nil {
				t.Fatal(err)
			}
			run, events := picturesTurn(t, e, Request{RequestID: "held", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
				Prompt: "Look at this.", Mode: "work", Workspace: workspace, MaxTokens: 100, MaxTurns: 3, Timeout: 10, Images: []images.Ref{ref}})
			held := 0
			for _, ev := range events {
				if ev.Kind == "pictures_held" {
					held++
				}
			}
			if run.State != Completed || len(b.seen()) < 2 || held != tc.want {
				t.Fatalf("run %s after %d calls said %d times that pictures may be held", run.State, len(b.seen()), held)
			}
		})
	}
}

func TestPicturesLocalAppliesToTheNextRequestOfTheSameTurn(t *testing.T) {
	workspace := projectLimitsWorkspace(t)
	local := new(atomic.Bool)
	b := &picturesBackend{script: func(n int, _ provider.Input) provider.Turn {
		if n == 0 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "keep", Name: runtools.PicturesLocalName, Arguments: json.RawMessage(`{"local":true}`)}}}
		}
		return provider.Turn{Text: "Done."}
	}}
	e, _ := picturesEngine(t, b, local)
	ref, err := e.Images.PutScoped(t.Context(), workspace, "attached.png", picturesPNG(t, 61))
	if err != nil {
		t.Fatal(err)
	}
	run, events := picturesTurn(t, e, Request{RequestID: "same-turn", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "Keep my pictures here.", Mode: "work", Workspace: workspace, MaxTokens: 100, MaxTurns: 3, Timeout: 10,
		Loop: LoopRequest{Version: 1}, Images: []images.Ref{ref}})
	inputs := b.seen()
	if run.State != Completed || len(inputs) < 2 || !local.Load() {
		t.Fatalf("run %s after %d calls, local=%t: %+v", run.State, len(inputs), local.Load(), run.Failure)
	}
	if _, ok := inputs[0].ImageData[ref.ID]; !ok || !picturesOffered(inputs[0]) {
		t.Fatalf("first call: picture sent=%t, offered=%t", ok, picturesOffered(inputs[0]))
	}
	for i, in := range inputs[1:] {
		if len(in.ImageData) != 0 {
			t.Fatalf("call %d after the change still carried %d pictures", i+1, len(in.ImageData))
		}
	}
	if got := picturesKeptCount(events); got != 1 {
		t.Fatalf("pictures_kept counted %d, want 1", got)
	}
}
