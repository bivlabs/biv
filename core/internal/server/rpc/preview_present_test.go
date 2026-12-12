package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type installedPreview struct {
	workspace  string
	port       int
	executable string
}

func (r installedPreview) Executable(context.Context) (string, error) { return r.executable, nil }
func (r installedPreview) OwnsPort(_ context.Context, ws, process string, port int) bool {
	return ws == r.workspace && process == "worker" && port == r.port
}

func TestPresentOnceReopenSameState(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const name = "entry.html"
	data := []byte("<!doctype html><title>List</title>")
	file := filepath.Join(ws, name)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	var status atomic.Int32
	var redirects atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+name {
			redirects.Add(1)
			http.NotFound(w, r)
			return
		}
		switch status.Load() {
		case 1:
			http.Redirect(w, r, "/other", 302)
		case 2:
			fmt.Fprint(w, "other")
		default:
			w.Write(data)
		}
	}))
	defer server.Close()
	address := server.URL + "/" + name
	origin, port, err := browser.DevTarget(address)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "installed")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	newEngine := func(dir string) *core.Engine {
		e, err := activefixture.New(t, ctx, core.Config{Directory: dir, Credentials: viewCredentials{}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := e.Close(); err != nil {
				t.Error(err)
			}
		})
		return e
	}
	f := newScreens(t)
	keys := setupDecisionKeys(t, f, "screen")
	ops := service.NewThreads(newEngine(t.TempDir()), present.English)
	ops.PreviewResolver = installedPreview{ws, port, exe}
	type visit struct{ id, origin, locator, state, version string }
	storage := map[string]string{}
	var visits []visit
	ops.PreviewWindow = func(ctx context.Context, workspace, run string, target browser.Preview) error {
		key, _, err := browser.DevTarget(target.URL)
		if err != nil {
			return err
		}
		visits = append(visits, visit{target.ResultID, key, target.StateLocator, artifactcheck.Digest([]byte(storage[workspace+key+target.StateLocator])), target.Version})
		return nil
	}
	v := newView(f.server.incarnation, nil)
	if err := RegisterPreview(f.server, ops); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Register("session/attach", v.attach); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Register("blob/read", v.readBlob); err != nil {
		t.Fatal(err)
	}
	if err := RegisterThreads(f.server, v, ops); err != nil {
		t.Fatal(err)
	}
	type peer struct {
		who control.Principal
		ctx context.Context
		sub *subscription
	}
	open := func(token string) peer {
		raw, _ := json.Marshal(decisionHello(token))
		who, life, reply := f.server.initialize(ctx, p.Message{ID: "init", Method: "session/initialize", Params: raw})
		if reply.Error != nil {
			t.Fatal(reply.Error)
		}
		var result p.InitializeResult
		if json.Unmarshal(reply.Result, &result) != nil || len(result.Features) != 0 {
			t.Fatal(string(reply.Result))
		}
		return peer{who: who, ctx: life}
	}
	attach := func(c *peer, q p.AttachParams) {
		raw, _ := json.Marshal(q)
		call := &requestCall{id: "attach", stop: func() {}, disconnect: func() {}}
		_, fault := v.attach(context.WithValue(c.ctx, requestCallKey{}, call), c.who, raw)
		if fault != nil {
			t.Fatal(fault)
		}
		c.sub = call.finish().(*subscription)
		c.sub.wake()
		t.Cleanup(c.sub.detach)
	}
	owner, watch := open(keys.Task.Token), open(keys.Task.Token)
	attach(&owner, p.AttachParams{})
	attach(&watch, p.AttachParams{})
	q, err := ops.PairApprovals(owner.ctx, owner.who, p.ApprovalPairParams{Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	open(p.PairingResponse(q.Challenge, ws, keys.Management.Token))
	th, err := ops.Start(owner.ctx, owner.who, p.ThreadStartParams{RequestKey: "reserve", Workspace: ws, Attendance: p.Attended})
	if err != nil {
		t.Fatal(err)
	}
	run := core.Run{ID: "verified", SessionID: core.SessionID(th.Thread.ID), SessionIndex: 1, State: core.Running, Attendance: p.Attended, CreatedAt: time.Now().UTC(),
		Request: core.Request{RequestID: "page", Workspace: ws, ClientID: keys.Task.Client.ID, Loop: p.LoopRequest{Version: 1}}}
	digest := artifactcheck.Digest(data)
	events := []core.Event{{Kind: "state", Run: new(run)}}
	page := artifactcheck.Page{}
	const locator = "fixture-storage-generation"
	add := func(action core.BrowserAction) {
		events = append(events, core.Event{Kind: "browser_action", BrowserAction: &action})
	}
	load := func() {
		page.Open(address, digest, "worker")
		add(core.BrowserAction{Action: "open", URL: address,
			Page:   &browser.PageInfo{Mode: "dev", Settled: true, URL: address, RequestedURL: address, DocumentSHA256: digest, StateLocator: locator},
			Server: &core.BrowserDevServer{ProcessID: "worker", RunID: string(run.ID), Port: port, Origin: origin}})
	}
	wait := func(condition string, met bool) {
		page.Wait(address, condition, met, uint64(len(events)+1))
		add(core.BrowserAction{Action: "wait", URL: address, Wait: &browser.WaitResult{URL: address, Condition: condition, Met: met, Value: "seed"}})
	}
	load()
	wait("text_gone", storage[ws+origin+locator] == "")
	page.Act(address, true)
	storage[ws+origin+locator] = "seed"
	add(core.BrowserAction{Action: "act", URL: address, Act: &core.BrowserActRecord{Settled: true, Action: "click"}, Target: &browser.Target{Name: "Add"}})
	wait("text", true)
	load()
	wait("text", storage[ws+origin+locator] == "seed")
	outcome, seq := page.Result(digest, 0)
	if outcome != "pass" {
		t.Fatal(outcome, seq)
	}
	events = append(events, core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Checks: []artifactcheck.Receipt{{ID: "added", Target: name, Digest: digest, Sequence: seq, Outcome: outcome}}}})
	card := p.ItemID(fmt.Sprintf("%s:%d", run.ID, len(events)))
	run.State = core.Completed
	events = append(events, core.Event{Kind: "state", Run: &run})
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	save := func(id core.RunID, unattended bool) {
		var buf bytes.Buffer
		for i, e := range events {
			e.Sequence, e.RunID, e.Time = uint64(i+1), id, run.CreatedAt
			if e.Run != nil {
				e.Run = new(*e.Run)
				e.Run.ID, e.Run.Sequence = id, e.Sequence
				e.Run.Request.RequestID = string(id)
				if unattended {
					e.Run.Attendance = p.Unattended
					e.Run.Request.Unattended = true
					e.Run.Request.RequestID = "headless"
				}
			}
			if err := json.NewEncoder(&buf).Encode(e); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "runs", string(id)+".jsonl"), buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(run.ID, false)
	save("outdated", false)
	save("headless", true)
	ops.Engine = newEngine(dir)
	c := consumer{v: v, source: ops.Engine, preview: ops, lang: present.English, cursor: map[core.RunID]uint64{}, active: map[core.RunID]*present.Run{}}
	deliver := func(id core.RunID, live bool) {
		if err := c.read(ctx, id, uint64(len(events)), live); err != nil {
			t.Fatal(err)
		}
		c.presentations.Wait()
	}
	deliver(run.ID, true)
	deliver(run.ID, true)
	want := visit{string(card), origin, locator, artifactcheck.Digest([]byte("seed")), digest}
	if !slices.Equal(visits, []visit{want}) {
		t.Fatalf("automatic visits: %+v", visits)
	}
	manual := func(c peer, id p.ItemID) *p.Error {
		raw, _ := json.Marshal(p.PreviewOpenParams{Item: id})
		_, fault := f.server.methods["preview/open"](c.ctx, c.who, raw)
		return fault
	}
	if fault := manual(owner, card); fault != nil {
		t.Fatal(fault)
	}
	if !slices.Equal(visits, []visit{want, want}) {
		t.Fatalf("reopen: %+v", visits)
	}
	checkFailure := func(why string) string {
		t.Helper()
		fault := manual(owner, card)
		if fault == nil || fault.Data == nil || fault.Data.Kind != p.ErrRefused || !strings.Contains(fault.Data.Message, file) {
			t.Fatalf("%s: %+v", why, fault)
		}
		return fault.Data.Message
	}
	if fault := manual(watch, card); fault == nil {
		t.Fatal("unpaired observer opened result")
	}
	status.Store(1)
	redirectReason := checkFailure("redirect")
	if redirects.Load() != 0 {
		t.Fatal("followed redirect")
	}
	status.Store(2)
	changedReason := checkFailure("served bytes")
	status.Store(0)
	if err := os.WriteFile(file, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if checkFailure("stored bytes") != changedReason {
		t.Fatal("inconsistent content-change reasons")
	}
	deliver("outdated", true)
	var fallback bool
	for {
		line, ok := watch.sub.next()
		if !ok {
			break
		}
		var msg p.Message
		if err := json.Unmarshal(line, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Method == "item/updated" {
			var n p.ItemChanged
			if err := json.Unmarshal(msg.Params, &n); err != nil {
				t.Fatal(err)
			}
			if n.Item.Turn == "outdated" && strings.Contains(n.Item.Text, changedReason) {
				fallback = true
			}
		}
	}
	if !fallback {
		t.Fatal("no automatic fallback for the changed file")
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	deliver("headless", true)
	if fault := manual(owner, p.ItemID(strings.Replace(string(card), "verified", "headless", 1))); fault == nil || fault.Data == nil || fault.Data.Message != file {
		t.Fatal("headless opened")
	}
	owner.sub.detach()
	service.ForgetAttendanceBindings(owner.ctx)
	reconnected := open(keys.Task.Token)
	attach(&reconnected, p.AttachParams{After: new(uint64(0)), Incarnation: v.start})
	for {
		if _, ok := reconnected.sub.next(); !ok {
			break
		}
	}
	delete(c.cursor, run.ID)
	deliver(run.ID, false)
	delete(c.cursor, run.ID)
	deliver(run.ID, true)
	server.Close()
	serverReason := checkFailure("missing server")
	if serverReason == changedReason || serverReason == redirectReason || changedReason == redirectReason {
		t.Fatal("failure reasons collapsed")
	}
	if len(visits) != 2 {
		t.Fatalf("unexpected visits: %+v", visits)
	}
}
