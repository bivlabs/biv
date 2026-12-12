package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/release"
	"github.com/bivlabs/biv/internal/release/fixture"
	"github.com/bivlabs/biv/internal/screen"
)

type setupSigner struct{}

func (setupSigner) Inspect(_ context.Context, path string) (release.Signature, error) {
	return release.Signature{Authorities: []string{"Developer ID Application: Fixture"}, TeamID: "TEAM123456",
		Identifier: filepath.Base(path), Intact: true, DeveloperID: true, HardenedRuntime: true}, nil
}

const setupCoreStub = `package main
import ("encoding/json"; "os"; "path/filepath"; "strings"; "syscall")
func main() {
 a:=os.Args[1:]; self,_:=os.Executable()
 if len(a)==5 && strings.Join(a[2:]," ")=="deps fetch --json" {
  state:=map[string]string{};fail:=false
  for _,id:=range []string{"browser","bun","uv"} {
   path:=filepath.Join(os.Getenv("HOME"),id)
   if _,e:=os.Stat(path);e==nil {state[id]="ready";continue}
   if id=="uv" && os.Getenv("BIV_TEST_DEPS_FAIL")!="" {state[id]="unavailable";fail=true;continue}
   if os.WriteFile(path,[]byte(id),0600)!=nil {os.Exit(44)};state[id]="ready"
  };json.NewEncoder(os.Stdout).Encode(state);if fail {os.Exit(45)};return
 }
 t:=os.Getenv("BIV_SETUP_TEST_BINARY"); if t=="" {os.Exit(46)}
 os.Setenv("BIV_TEST_CORE","1");os.Setenv("BIV_TEST_CORE_EXE",self)
 if syscall.Exec(t,append([]string{t},a...),os.Environ())!=nil {os.Exit(47)}
}`

func TestLocalReleaseInstallRepairAndFirstTask(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("the release is for Macs with Apple silicon")
	}
	t.Setenv("TMPDIR", "/tmp")
	from, home, tools := t.TempDir(), t.TempDir(), t.TempDir()
	dir := filepath.Join(t.TempDir(), "release")
	fixture.Programs(t, from, `package main
import ("context"; "fmt"; "os"; "github.com/bivlabs/biv/internal/cli")
func main() {
 args:=os.Args[1:]; if len(args)==1 && args[0]=="--placement" {fmt.Println(`+"`"+`{"placement":"ok","hosts":[]}`+"`"+`);return}
 if len(args)>0 && args[0]=="setup" {args=append(args,"--data-dir",os.Getenv("BIV_TEST_DATA"))}
 if err:=cli.Run(context.Background(),args,cli.Streams{In:os.Stdin,Out:os.Stdout,Err:os.Stderr});err!=nil {fmt.Fprintln(os.Stderr,err);os.Exit(cli.ExitCode(err))}
}`, setupCoreStub)
	inv, err := release.Assemble(t.Context(), release.Options{From: from, Dir: dir, Installer: filepath.Join(t.TempDir(), "install.sh"),
		Script: "../../install.sh", Team: "TEAM123456"}, setupSigner{})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	bin, rc := filepath.Join(home, "bin"), filepath.Join(home, ".zprofile")
	before := []byte(fmt.Sprintf("export PATH=%q:\"$PATH\"\nexport FIRST=1\n# keep", tools))
	fixture.Write(t, rc, before)
	script, err := filepath.Abs("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"HOME": home, "ZDOTDIR": home, "TMPDIR": t.TempDir(), "PATH": tools, "SHELL": "/bin/zsh",
		"XDG_CONFIG_HOME": home, "XDG_DATA_HOME": home, "BIV_SETUP_TEST_BINARY": self,
		"BIV_INSTALL_DIR": bin, "BIV_INVENTORY_SHA256": fmt.Sprintf("%x", sha256.Sum256(manifest)),
		"BIV_INSTALL_NO_SETUP": "", "BIV_TEST_DEPS_FAIL": "1", "BIV_INSTALL_LANG": "en",
	} {
		t.Setenv(key, value)
	}
	if err := os.Symlink("/usr/bin/true", filepath.Join(tools, "git")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	run := func(ok bool, exe string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if (err == nil) != ok {
			t.Fatalf("%s %v: %v, stdout %q stderr %q", exe, args, err, stdout.String(), stderr.String())
		}
		return stdout.String()
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	checked := 0
	for _, e := range inv.Entries {
		if e.Target != runtime.GOARCH {
			continue
		}
		asset := filepath.Join(dir, e.Archive)
		good := read(asset)
		if e.Class != release.Release || fmt.Sprintf("%x", sha256.Sum256(good)) != e.ArchiveSHA256 {
			t.Fatal(e)
		}
		corrupt := bytes.Clone(good)
		corrupt[9] ^= 1
		fixture.Write(t, asset, corrupt)
		run(false, "/bin/sh", script, "--source", dir)
		if _, err := os.Stat(bin); !os.IsNotExist(err) || !bytes.Equal(read(rc), before) {
			t.Fatal("partial install", err)
		}
		fixture.Write(t, asset, good)
		checked++
	}
	if checked != 4 {
		t.Fatal(checked)
	}
	config := filepath.Join(home, ".biv", "settings")
	data := t.TempDir()
	t.Setenv("BIV_TEST_DATA", data)
	serveSetupEngine(t, filepath.Join(data, "core.sock"), "missing")
	serveScreen(t, filepath.Join(data, "core-rpc.sock"), "")
	work := t.TempDir()
	t.Chdir(work)
	work, err = os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	run(false, "/bin/sh", script, "--source", dir)
	biv := filepath.Join(bin, "biv")
	if got := strings.TrimSpace(run(true, "/bin/zsh", "-lc", "command -v biv")); got != biv {
		t.Fatal(got)
	}
	r := readSetupResult(t, run(false, biv, "setup", "--json"))
	if r.Next != "biv setup --repair" || r.Components["uv"].State != "unavailable" || r.Components["computer"].State != "ready" ||
		r.Components["uv"].Repair != r.Next || r.Components["sign-in"].State != "missing" {
		t.Fatal(r)
	}
	stable := make(map[string]os.FileInfo)
	for _, path := range []string{biv, filepath.Join(bin, "biv-core"), rc, filepath.Join(config, "runtime.json"),
		filepath.Join(bin, "biv-computer"), filepath.Join(home, "bun"), filepath.Join(home, "browser")} {
		stable[path], err = os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BIV_TEST_DEPS_FAIL", "")
	run(true, "/bin/zsh", "-lc", r.Next)
	if string(read(filepath.Join(home, "uv"))) != "uv" {
		t.Fatal("runner not restored")
	}
	for path, previous := range stable {
		now, err := os.Stat(path)
		if err != nil || !os.SameFile(previous, now) || now.ModTime() != previous.ModTime() {
			t.Fatal("repair changed", path, err)
		}
	}
	r = readSetupResult(t, run(true, biv, "setup", "--repair", "--json"))
	if r.Next != r.Components["sign-in"].Repair || r.Next != "biv setup --sign-in" {
		t.Fatal(r)
	}
	setupHere := func(args []string, streams cli.Streams) error {
		return cli.RunSetupWithComputer(ctx, args, streams, filepath.Join(bin, "biv-computer"), "ok")
	}
	var turns []p.Turn
	t.Cleanup(cli.SetOpenScreen(func(ctx context.Context, opts screen.Options) error {
		if opts.Workspace != work {
			return fmt.Errorf("unexpected workspace %q", opts.Workspace)
		}
		result, err := opts.Connection.StartTurn(ctx, p.TurnStartParams{Thread: "new", RequestKey: "first", Text: "hello"})
		turns = append(turns, result.Turn)
		return err
	}))
	var out bytes.Buffer
	signInArgs := strings.Fields(r.Next)[1:]
	if err := setupHere(signInArgs, cli.Streams{In: strings.NewReader("n\n"), Out: &out, Err: io.Discard}); err == nil ||
		len(turns) != 0 || !strings.HasSuffix(strings.TrimSpace(out.String()), r.Next) {
		t.Fatal("declined sign-in was treated as complete", err, turns)
	}
	out.Reset()
	if err := setupHere(signInArgs, cli.Streams{In: strings.NewReader("y\n"), Out: &out, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].State != p.TurnCompleted || turns[0].Thread != "new" {
		t.Fatal(turns)
	}
	out.Reset()
	if err := setupHere([]string{"setup", "--repair", "--no-input"}, cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard}); err != nil ||
		len(turns) != 1 || !slices.Equal(talkRows(out.String()), []string{"biv"}) {
		t.Fatal("no-input on a terminal", err, turns, out.String())
	}
	for _, args := range [][]string{{"setup", "--no-input"}, {"setup"}} {
		if got := talkRows(run(true, biv, args...)); !slices.Equal(got, []string{"biv"}) {
			t.Fatal(got)
		}
	}
	if err := os.Remove(filepath.Join(config, "client.json")); err != nil {
		t.Fatal(err)
	}
	r = readSetupResult(t, run(false, biv, "setup", "--repair", "--json"))
	if r.Components["biv-core"].State != "unavailable" || r.Next != r.Components["biv-core"].Repair {
		t.Fatal("task connection missing", r)
	}
	run(true, "/bin/zsh", "-lc", r.Next)
	if err := os.Remove(filepath.Join(config, "management.json")); err != nil {
		t.Fatal(err)
	}
	r = readSetupResult(t, run(false, biv, "setup", "--repair", "--json"))
	if r.Components["sign-in"].State != "unchecked" || r.Next == "biv setup --sign-in" {
		t.Fatal("management connection missing", r)
	}
	run(true, "/bin/zsh", "-lc", r.Next)
	core := filepath.Join(bin, "biv-core")
	wantCore := fileDigest(t, core)
	if err := os.WriteFile(core, []byte("damaged"), 0700); err != nil {
		t.Fatal(err)
	}
	r = readSetupResult(t, run(false, biv, "setup", "--json"))
	if r.Components["biv-core"].State != "unavailable" || r.Components["biv-core"].Repair != r.Next ||
		!slices.Contains(strings.Fields(r.Next), "--source") {
		t.Fatal(r)
	}
	regPath := filepath.Join(config, "runtime.json")
	regBefore, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	run(true, "/bin/zsh", "-lc", r.Next)
	regAfter, err := os.Stat(regPath)
	if fileDigest(t, core) != wantCore {
		t.Fatal("repair did not restore the original release")
	}
	if err != nil || !os.SameFile(regBefore, regAfter) {
		t.Fatal("launcher repair replaced the existing registration", err)
	}
	if now, err := os.Stat(biv); err != nil || !os.SameFile(stable[biv], now) {
		t.Fatal("repair replaced the healthy launcher", err)
	}
	computer := filepath.Join(bin, "biv-computer")
	wantComputer := fileDigest(t, computer)
	if err := os.WriteFile(computer, []byte("damaged"), 0o755); err != nil {
		t.Fatal(err)
	}
	r = readSetupResult(t, run(false, biv, "setup", "--json"))
	if r.Components["computer"].State != "unavailable" || r.Components["computer"].Repair != r.Next ||
		!slices.Contains(strings.Fields(r.Next), "--source") {
		t.Fatal(r)
	}
	run(true, "/bin/zsh", "-lc", r.Next)
	if fileDigest(t, computer) != wantComputer {
		t.Fatal("repair did not restore the computer program")
	}
	video := filepath.Join(bin, "biv-video")
	wantVideo := fileDigest(t, video)
	if err := os.WriteFile(video, []byte("damaged"), 0o755); err != nil {
		t.Fatal(err)
	}
	r = readSetupResult(t, run(false, biv, "setup", "--json"))
	if r.Components["biv"].State != "unavailable" || r.Components["biv"].Repair != r.Next ||
		!slices.Contains(strings.Fields(r.Next), "--source") {
		t.Fatal(r)
	}
	run(true, "/bin/zsh", "-lc", r.Next)
	if fileDigest(t, video) != wantVideo {
		t.Fatal("repair did not restore the video program")
	}
	extra := []byte("\nexport SECOND=2\n")
	fixture.Write(t, rc, append(read(rc), extra...))
	run(true, "/bin/sh", script, "--undo")
	if !bytes.Equal(read(rc), append(before, extra...)) {
		t.Fatal("undo changed user entries")
	}
}
