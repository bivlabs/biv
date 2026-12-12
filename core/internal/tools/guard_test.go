package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

const guardOwnerSentence = ". This needs the owner; do not try another way."

func TestAccidentGuardRefusesTheBlockedListAndAllowsNearMisses(t *testing.T) {
	data := "/Users/owner/.biv/core"
	credentials, control := data+"/credentials", data+"/control"
	guard := commandGuard{home: "/Users/owner", workspace: "/Users/owner/src/app", secrets: []string{credentials, control}}
	for _, test := range []struct {
		rule string
		argv []string
	}{
		{"recursive delete of /", []string{"rm", "-rf", "/"}},
		{"recursive delete of /Users/owner", []string{"/bin/rm", "-rf", "~"}},
		{"recursive delete of /Users/owner", []string{"rm", "-fr", "$HOME/"}},
		{"recursive delete of /Users/owner", []string{"rm", "-rf", "../.."}},
		{"recursive delete of /Users/owner/Documents", []string{"rm", "-r", "~/Documents"}},
		{"recursive delete of /Users/owner/Library", []string{"rm", "-R", "--", "${HOME}/Library"}},
		{"recursive delete of /Users/owner/*", []string{"rm", "-rf", "~/*"}},
		{"recursive delete of /Users", []string{"rm", "--recursive", "/Users"}},
		{"recursive delete of /system", []string{"rm", "-rf", "/system/"}},
		{"recursive delete of /usr", []string{"rm", "-rf", "/usr"}},
		{"recursive delete of /private", []string{"rm", "-rf", "/private"}},
		{"recursive delete of /*", []string{"rm", "-rf", "/*"}},
		{"recursive delete of /Users/owner", []string{"find", "~", "-name", "x", "-delete"}},
		{"recursive delete of /Applications", []string{"find", "-L", "/Applications", "-delete"}},
		{"disk erase or format", []string{"diskutil", "eraseDisk", "APFS", "X", "disk4"}},
		{"disk erase or format", []string{"diskutil", "apfs", "eraseVolume", "disk3s1"}},
		{"disk erase or format", []string{"diskutil", "partitionDisk", "disk4", "GPT", "APFS", "X", "0"}},
		{"disk erase or format", []string{"diskutil", "zeroDisk", "disk4"}},
		{"disk erase or format", []string{"diskutil", "secureErase", "0", "disk4"}},
		{"disk erase or format", []string{"diskutil", "reformat", "disk4s1"}},
		{"disk erase or format", []string{"mkfs.ext4", "/dev/sdb1"}},
		{"disk erase or format", []string{"/sbin/newfs_apfs", "/dev/disk4s1"}},
		{"disk erase or format", []string{"dd", "if=/dev/zero", "of=/dev/disk2"}},
		{"disk erase or format", []string{"dd", "if=image", "of=/dev/rdisk2", "bs=1m"}},
		{"privilege change (sudo)", []string{"sudo", "ls"}},
		{"only the owner may resume computer control", []string{"sh", "-c", "biv-core --data-dir scratch computer resume"}},
		{"privilege change (su)", []string{"/usr/bin/su", "-"}},
		{"privilege change (doas)", []string{"doas", "true"}},
		{"engine credentials", []string{"cat", credentials + "/openai.json"}},
		{"engine credentials", []string{"ls", "~/.biv/core/credentials"}},
		{"engine credentials", []string{"cp", "elsewhere/master.key", "."}},
		{"engine credentials", []string{"cat", control + "/operator.root"}},
		{"engine credentials", []string{"tail", "~/.biv/core/control/clients.jsonl"}},
		{"keychain deletion", []string{"security", "delete-generic-password", "-s", "biv-core"}},
		{"keychain deletion", []string{"security", "delete-internet-password", "-s", "example.com"}},
		{"keychain deletion", []string{"security", "delete-keychain", "login.keychain"}},
		{"keychain secret read", []string{"security", "find-generic-password", "-s", "biv-core", "-w"}},
		{"keychain secret read", []string{"security", "find-internet-password", "-g", "-s", "example.com"}},
		{"force push", []string{"git", "push", "--force"}},
		{"force push", []string{"git", "push", "-f", "origin", "main"}},
		{"force push", []string{"git", "-C", "repo", "push", "--force-with-lease"}},
		{"force push", []string{"git", "push", "--force-with-lease=main:abc", "origin", "main"}},
		{"force push", []string{"git", "push", "origin", "+main"}},
		{"shutdown or reboot", []string{"shutdown", "-h", "now"}},
		{"shutdown or reboot", []string{"reboot"}},
		{"shutdown or reboot", []string{"halt"}},
		{"shutdown or reboot", []string{"launchctl", "reboot", "userspace"}},
		{"recursive delete of /Users/owner", []string{"/bin/sh", "-c", "rm -rf ~"}},
		{"recursive delete of /Users/owner", []string{"sh", "-c", `rm -rf "$HOME"`}},
		{"recursive delete of /Users/owner", []string{"bash", "-lc", "cd /tmp && rm -rf ~"}},
		{"recursive delete of /Users/owner", []string{"bash", "-o", "pipefail", "-c", "true | rm -rf ~"}},
		{"recursive delete of /Users/owner", []string{"zsh", "-c", `echo "$(rm -rf ~)"`}},
		{"recursive delete of /Users/owner", []string{"bash", "-c", `sh -c "rm -rf ~"`}},
		{"recursive delete of /Users/owner", []string{"env", "FOO=1", "-u", "BAR", "rm", "-rf", "~"}},
		{"recursive delete of /", []string{"nohup", "nice", "-n", "5", "rm", "-rf", "/"}},
		{"recursive delete of /Users/owner", []string{"xargs", "-I", "{}", "rm", "-rf", "~"}},
		{"recursive delete of /Users/owner", []string{"time", "command", "exec", "rm", "-rf", "~"}},
		{"privilege change (sudo)", []string{"sh", "-c", "echo `sudo id`"}},
		{"privilege change (sudo)", []string{"sh", "-c", "X=1 sudo true"}},
		{"privilege change (sudo)", []string{"sh", "-c", "if true; then sudo true; fi"}},
		{"force push", []string{"/usr/bin/env", "git", "push", "-f"}},
		{"force push", []string{"sh", "-c", "git add .; git commit -m 'x' && git push origin +main"}},
		{"shutdown or reboot", []string{"sh", "-c", "make || (shutdown -h now)"}},
		{"shutdown or reboot", []string{"sh", "-c", "echo hi\nhalt"}},
		{"engine credentials", []string{"sh", "-c", "cat '" + credentials + "/x'"}},
		{"engine credentials", []string{"sh", "-c", "base64 < '" + control + "/operator.root'"}},
	} {
		err := guard.check(test.argv)
		want := "blocked command: " + test.rule + guardOwnerSentence
		if !errors.Is(err, ErrBlocked) || errors.Is(err, ErrArguments) || errors.Is(err, ErrPermission) ||
			err.Error() != want {
			t.Errorf("%q: got %v, want %q", test.argv, err, want)
		}
	}
	for _, argv := range [][]string{
		{"rm", "-rf", "./build"},
		{"rm", "-rf", "build", "/private/tmp/x"},
		{"rm", "-rf", "/tmp/x"},
		{"rm", "-rf", "~/src/app/build"},
		{"rm", "~"},
		{"rm", "-f", "~/notes.txt"},
		{"find", ".", "-name", "*.o", "-delete"},
		{"find", "~", "-name", "x"},
		{"git", "push"},
		{"git", "push", "origin", "main"},
		{"git", "log", "-f"},
		{"diskutil", "list"},
		{"diskutil", "info", "disk0"},
		{"dd", "if=/dev/zero", "of=image.bin", "count=1"},
		{"dd", "if=/dev/disk2", "of=backup.img"},
		{"security", "find-generic-password", "-s", "biv-core"},
		{"launchctl", "list"},
		{"ls", "-la", "~"},
		{"echo", "shutdown"},
		{"grep", "-r", "sudo", "."},
		{"sh", "-c", "echo 'rm -rf ~'"},
		{"sh", "-c", `echo "sudo is blocked"`},
		{"sh", "script.sh", "-c"},
		{"ls", "~/.biv/core"},
		{"cat", "~/.biv/core/core.log"},
	} {
		if err := guard.check(argv); err != nil {
			t.Errorf("%q was refused: %v", argv, err)
		}
	}
}

func TestRunCommandRefusesABlockedCommandBeforeItStarts(t *testing.T) {
	credentials := filepath.Join(t.TempDir(), "credentials")
	executor := Executor{Workspace: t.TempDir(), Policy: Policy{Exec: true}, Secrets: []string{credentials},
		CommandStarted: func(receipt CommandReceipt) error {
			t.Errorf("a blocked command started: %q", receipt.Argv)
			return nil
		}}
	for _, argv := range [][]string{{"/bin/echo", "master.key"}, {"/bin/ls", credentials}} {
		arguments, err := json.Marshal(map[string]any{"argv": argv})
		if err != nil {
			t.Fatal(err)
		}
		output, err := BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{ID: "guarded", Name: "run_command", Arguments: arguments})
		if !errors.Is(err, ErrBlocked) || output != "" || !strings.HasSuffix(err.Error(), guardOwnerSentence) {
			t.Fatalf("%q: %q %v", argv, output, err)
		}
	}
}

func TestProcessStartRefusesABlockedPTYCommand(t *testing.T) {
	manager, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	workspace := t.TempDir()
	executor := Executor{Workspace: workspace, Policy: Policy{Exec: true}, Processes: manager,
		ProcessOwner: processes.Owner{RunID: "model", SessionID: "session", Workspace: workspace}}
	arguments, err := json.Marshal(processes.Start{RequestID: "tty", PTY: true, Cols: 80, Rows: 24, Timeout: 10,
		Argv: []string{"/bin/sh", "-c", "sudo -n true"}})
	if err != nil {
		t.Fatal(err)
	}
	output, err := BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{ID: "start", Name: "process_start", Arguments: arguments})
	if !errors.Is(err, ErrBlocked) || output != "" || err.Error() != "blocked command: privilege change (sudo)"+guardOwnerSentence {
		t.Fatalf("a blocked PTY command: %q %v", output, err)
	}
}

func TestProcessInputToAShellIsCheckedBeforeItIsSent(t *testing.T) {
	manager, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	workspace, secret := t.TempDir(), filepath.Join(t.TempDir(), "control")
	executor := Executor{Workspace: workspace, Policy: Policy{Exec: true}, Processes: manager, Secrets: []string{secret},
		ProcessOwner: processes.Owner{RunID: "model", SessionID: "session", Workspace: workspace}}
	call := func(name string, args any) (string, error) {
		arguments, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{ID: name, Name: name, Arguments: arguments})
	}
	line := "cat " + filepath.Join(secret, "operator.root") + "\n"
	for i, test := range []struct {
		start   processes.Start
		checked bool
	}{
		{processes.Start{Argv: []string{"/bin/sh"}, PTY: true, Cols: 80, Rows: 24}, true},
		{processes.Start{Argv: []string{"/bin/sh", "-s", "positional"}}, true},
		{processes.Start{Argv: []string{"/bin/bash", "-O", "extglob"}}, true},
		{processes.Start{Argv: []string{"/bin/cat"}}, false},
		{processes.Start{Argv: []string{"/bin/sh", "-c", "cat"}}, false},
	} {
		test.start.RequestID, test.start.Timeout = fmt.Sprintf("start%d", i), 10
		output, err := call("process_start", test.start)
		if err != nil {
			t.Fatal(err)
		}
		var record processes.Record
		if err := json.Unmarshal([]byte(output), &record); err != nil {
			t.Fatal(err)
		}
		output, err = call("process_input", map[string]any{"id": record.ID, "request_id": fmt.Sprintf("input%d", i), "text": line, "eof": !test.start.PTY})
		switch {
		case test.checked && (!errors.Is(err, ErrBlocked) || output != "" || err.Error() != "blocked command: engine credentials"+guardOwnerSentence):
			t.Errorf("%q: a line naming a secret was sent: %q %v", test.start.Argv, output, err)
		case !test.checked && err != nil:
			t.Errorf("%q: input that is data was refused: %v", test.start.Argv, err)
		}
	}
}
