package desktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/images"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func scratch(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if len(filepath.Join(dir, "helper.sock")) > 100 {
		var err error
		dir, err = os.MkdirTemp("/private/tmp", "biv-f-")
		must(t, err)
		t.Cleanup(func() { must(t, os.RemoveAll(dir)) })
	}
	must(t, os.Chmod(dir, 0700))
	return dir
}

func session(t *testing.T) (context.Context, string, *Listener) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	dir := scratch(t)
	l, err := Listen(dir)
	must(t, err)
	t.Cleanup(func() { must(t, l.Close()) })
	return ctx, dir, l
}

func dial(t *testing.T, ctx context.Context, dir string) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "helper.sock"))
	must(t, err)
	t.Cleanup(func() { conn.Close() })
	deadline, _ := ctx.Deadline()
	must(t, conn.SetDeadline(deadline))
	return conn
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "contract", name))
	must(t, err)
	return bytes.TrimSpace(data)
}

func fixturePNG(t *testing.T) []byte {
	t.Helper()
	data, err := hex.DecodeString(string(fixture(t, "window.png.hex")))
	must(t, err)
	return data
}

type fakeHelper struct {
	conn net.Conn
	r    *bufio.Reader
	wire [][]byte
	dir  string
}

func connectFake(t *testing.T, ctx context.Context, dir string) *fakeHelper {
	t.Helper()
	conn := dial(t, ctx, dir)
	token, err := os.ReadFile(filepath.Join(dir, "token"))
	must(t, err)
	wire := bytes.Split(bytes.ReplaceAll(fixture(t, "basic.jsonl"), []byte("$TOKEN"), token), []byte("\n"))
	f := &fakeHelper{conn, bufio.NewReader(conn), wire, dir}
	f.send(t)
	f.expect(t)
	return f
}

func admitProgram(t *testing.T, ctx context.Context, l *Listener, connect func()) *Client {
	t.Helper()
	wait, stop := l.Await()
	defer stop()
	connect()
	c, err := wait(ctx)
	must(t, err)
	return c
}

func (f *fakeHelper) send(t *testing.T) {
	t.Helper()
	_, err := f.conn.Write(append(bytes.Clone(f.wire[0]), '\n'))
	must(t, err)
	f.wire = f.wire[1:]
}

func (f *fakeHelper) expect(t *testing.T) {
	t.Helper()
	line, err := f.r.ReadBytes('\n')
	must(t, err)
	var want, got map[string]any
	must(t, json.Unmarshal(f.wire[0], &want))
	must(t, json.Unmarshal(line, &got))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frame mismatch: got %s; want %s", line, f.wire[0])
	}
	f.wire = f.wire[1:]
}

func (f *fakeHelper) exchange(t *testing.T) {
	t.Helper()
	f.expect(t)
	if bytes.Contains(f.wire[0], []byte(`"screenshot"`)) {
		must(t, os.WriteFile(filepath.Join(f.dir, "shots", "window.png"), fixturePNG(t), 0600))
	}
	f.send(t)
}

func TestDesktopSharedTranscript(t *testing.T) {
	ctx, dir, l := session(t)
	var f *fakeHelper
	client := admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, dir) })
	if p := client.InitialPermissions(); p != (Permissions{Accessibility: true}) {
		t.Fatalf("initial grants: %+v", p)
	}
	store, err := images.Open(filepath.Join(dir, "images"))
	must(t, err)
	finished := make(chan error, 1)
	go func() {
		finished <- func() error {
			if err := client.call(ctx, TaskBeginMethod, struct{}{}, &struct{}{}); err != nil {
				return err
			}
			apps, err := client.Apps(ctx)
			if err != nil || len(apps) != 1 || apps[0].Name != "Notes" {
				return errors.Join(err, errors.New("unexpected app listing"))
			}
			app := apps[0].BundleID
			obs, err := client.Observe(ctx, Window{App: app}, store.Put)
			if err != nil {
				return err
			}
			_, data, err := store.Get(ctx, obs.Image.ID)
			if err != nil || len(data) != 69 || len(obs.Tree.Children) != 1 {
				return errors.Join(err, errors.New("missing stored image or AX child"))
			}
			action := Action{App: app, Action: Press, Ref: obs.Tree.Children[0].Ref}
			target, err := client.Resolve(ctx, action)
			if err != nil || target.Description != "Format" || target.BundleID != app {
				return errors.Join(err, errors.New("wrong resolved target"))
			}
			result, err := client.Act(ctx, action)
			if err != nil || !result.Applied {
				return errors.Join(err, errors.New("missing action receipt"))
			}
			return client.OpenPermission(ctx, ScreenRecording)
		}()
	}()
	for range 6 {
		f.exchange(t)
	}
	select {
	case err := <-finished:
		must(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	entries, err := os.ReadDir(filepath.Join(dir, "shots"))
	must(t, err)
	if len(entries) != 0 {
		t.Fatalf("handoff left %v", entries)
	}
	for _, name := range []string{AppLaunched, FocusedWindowChanged} {
		if !bytes.Contains(f.wire[0], []byte(name)) {
			t.Fatal("missing change notification:", name)
		}
		changed := client.Changes()
		f.send(t)
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if client.Stopped() {
			t.Fatal("a desktop change must not stop the connection")
		}
	}
	for _, want := range []Event{{Method: Stopped}, {PermissionsChanged, Permissions{true, true}}, {Method: Intervened}} {
		f.send(t)
		select {
		case got := <-client.Events():
			if got != want {
				t.Fatalf("event %+v, want %+v", got, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	go func() { finished <- client.call(ctx, TaskEndMethod, struct{}{}, &struct{}{}) }()
	f.exchange(t)
	must(t, <-finished)
	if len(f.wire) != 0 {
		t.Fatal("transcript not exhausted")
	}
}
