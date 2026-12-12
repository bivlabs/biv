package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func pictureFile(t *testing.T, dir, name string) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path, b.Bytes()
}

func TestPrintImageRefusedBeforeConnecting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	dir, err := os.MkdirTemp("/tmp", "biv-picture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "rpc")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan int, 1)
	go func() {
		n := 0
		for {
			c, err := listener.Accept()
			if err != nil {
				accepted <- n
				return
			}
			n++
			c.Close()
		}
	}()
	files := t.TempDir()
	large := filepath.Join(files, "large.png")
	if err := os.WriteFile(large, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, 25<<20+1); err != nil {
		t.Fatal(err)
	}
	text := filepath.Join(files, "notes.png")
	if err := os.WriteFile(text, []byte("not a picture"), 0600); err != nil {
		t.Fatal(err)
	}
	moving := filepath.Join(files, "moving.gif")
	frame := func() *image.Paletted {
		return image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	}
	var anim bytes.Buffer
	if err := gif.EncodeAll(&anim, &gif.GIF{Image: []*image.Paletted{frame(), frame()}, Delay: []int{1, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moving, anim.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	picture, _ := pictureFile(t, files, "ok.png")
	nine := []string{}
	for range 9 {
		nine = append(nine, "--image", picture)
	}
	capability := filepath.Join(dir, "capability")
	delivery, err := json.Marshal(map[string]any{"version": 1, "socket": socket, "token": "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(capability, delivery, 0600); err != nil {
		t.Fatal(err)
	}
	endpoint := []string{"--core-socket", socket, "--capability-file", capability}
	for name, args := range map[string][]string{
		"too large":         {"-p", "--image", large, "look"},
		"not a picture":     {"-p", "--image", text, "look"},
		"moving picture":    {"-p", "--image", moving, "look"},
		"nine pictures":     append(append([]string{"-p"}, nine...), "look"),
		"stream and json":   {"-p", "--stream-json", "--json", "look"},
		"picture on resume": {"-p", "--resume", "--image", picture},
		"picture without p": {"--image", picture},
		"stream without p":  {"--stream-json"},
	} {
		var out bytes.Buffer
		err := Run(t.Context(), append(slices.Clone(endpoint), args...), Streams{In: strings.NewReader(""), Out: &out, Err: &bytes.Buffer{}})
		if ExitCode(err) != ExitUsage || out.Len() != 0 {
			t.Errorf("%s: exit %d, err %v, output %q", name, ExitCode(err), err, out.String())
		}
	}
	listener.Close()
	if n := <-accepted; n != 0 {
		t.Fatalf("%d connections before the refusal", n)
	}
}

func testPictureAndStreamPrint(t *testing.T, ctx context.Context, ws string, s entryPeer) {
	t.Helper()
	picture, data := pictureFile(t, ws, "picture.png")
	seen := s.invoke(ctx, "", nil, "-p", "--json", "--image", picture, "picture").receipt(t, p.RunDone)
	if want := fmt.Sprintf("user:%x", sha256.Sum256(data)); seen.Report != want {
		t.Fatalf("model saw %q, want %q", seen.Report, want)
	}
	for _, tc := range []struct {
		prompt  string
		outcome p.RunOutcome
	}{{"stream", p.RunDone}, {"failed", p.RunFailed}} {
		r := s.invoke(ctx, "", nil, "-p", "--stream-json", tc.prompt)
		lines := strings.Split(strings.TrimSuffix(r.text, "\n"), "\n")
		var receipt p.TurnReceipt
		last := map[string]json.RawMessage{}
		if json.Unmarshal([]byte(lines[len(lines)-1]), &receipt) != nil || json.Unmarshal([]byte(lines[len(lines)-1]), &last) != nil ||
			last["method"] != nil || receipt.Outcome != tc.outcome || ExitCode(r.err) != p.ReceiptExit(tc.outcome) {
			t.Fatalf("%s: last line %q, exit %d", tc.prompt, lines[len(lines)-1], ExitCode(r.err))
		}
		testStreamRecords(t, tc.prompt, lines[:len(lines)-1], receipt)
	}
}

func testStreamRecords(t *testing.T, name string, lines []string, receipt p.TurnReceipt) {
	t.Helper()
	var prev uint64
	var methods []string
	for _, line := range lines {
		var m p.Message
		var v struct {
			p.Change
			Thread *struct{ ID p.ThreadID }
			Turn   json.RawMessage
			Item   *struct{ Turn p.TurnID }
		}
		if json.Unmarshal([]byte(line), &m) != nil || m.JSONRPC != "2.0" || m.ID != "" || m.Method == "" ||
			json.Unmarshal(m.Params, &v) != nil || v.Seq <= prev {
			t.Fatalf("%s: record %q after seq %d", name, line, prev)
		}
		prev = v.Seq
		methods = append(methods, m.Method)
		var turn p.Turn
		own := false
		switch {
		case m.Method == "thread/updated":
			own = v.Thread != nil && v.Thread.ID == receipt.Thread
		case strings.HasPrefix(m.Method, "turn/"):
			own = json.Unmarshal(v.Turn, &turn) == nil && turn.ID == receipt.Turn && turn.Thread == receipt.Thread
		case m.Method == "item/delta":
			var id p.TurnID
			own = json.Unmarshal(v.Turn, &id) == nil && id == receipt.Turn
		case strings.HasPrefix(m.Method, "item/"):
			own = v.Item != nil && v.Item.Turn == receipt.Turn
		}
		if !own {
			t.Fatalf("%s: record of another run: %q", name, line)
		}
	}
	if !slices.Contains(methods, "turn/started") || !slices.Contains(methods, "turn/completed") || methods[len(methods)-1] != "turn/completed" {
		t.Fatalf("%s: methods %v", name, methods)
	}
}
