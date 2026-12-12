package present

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func interpreterRun(t *testing.T, loop bool) []core.Event {
	t.Helper()
	start := state(core.Running)
	if loop {
		start = loopStart()
	}
	events := []core.Event{start}
	for _, c := range []struct{ id, argv, receipt string }{
		{"go", `["go","test","./..."]`, `"executable":"/opt/bin/go","outcome":"exited","exit_code":0,"output_state":"complete"`},
		{"inline", `["python3","-c","print(1)"]`, `"executable":"/opt/bin/python3","outcome":"exited","exit_code":0,"output_state":"complete","interpreter":"python3.12"`},
		{"failed", `["python3","monthly.py"]`, `"executable":"/opt/bin/python3","outcome":"exited","exit_code":1,"output_state":"complete","interpreter":"python3.12"`},
		{"absent", `["gcc","x.c"]`, `"outcome":"launch_failed","exit_code":null,"output_state":"unavailable"`},
		{"stage", `["python3","stage1.py"]`, `"executable":"/opt/bin/python3","outcome":"exited","exit_code":0,"output_state":"complete","interpreter":"python3.12"`},
		{"missing", `["python3","stage2.py"]`, `"outcome":"launch_failed","exit_code":null,"output_state":"unavailable","interpreter":"python3"`},
	} {
		call := provider.ToolCall{ID: c.id, Name: "run_command", Arguments: []byte(`{"argv":` + c.argv + `}`)}
		var receipt tools.CommandReceipt
		if err := json.Unmarshal([]byte(`{"tool_call_id":"`+c.id+`","argv":`+c.argv+`,"cwd":"/w",`+c.receipt+`}`), &receipt); err != nil {
			t.Fatal(err)
		}
		events = append(events, core.Event{Kind: "tool_started", ToolCall: &call},
			core.Event{Kind: "command_finished", Command: &core.CommandEvidence{Receipt: receipt}},
			core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: c.id, Content: `{"exit_code":0,"output":""}`}})
	}
	return journal(append(events, state(core.Completed))...)
}

func interpreterHash(t *testing.T, items []protocol.Item) string {
	t.Helper()
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestInterpreterRowsKeepHeadBytes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	want := map[Lang][2]string{
		English: {"89f61a0f8bd1efd7ac6842d900122dce81887ec906e7a56f4073eba83fc6889f", "4d1571a08a30221832b5a44a76198819eff95c754607d83f105ce6a3cae2bcfc"},
		Korean:  {"6acd02dec1dc5fd45b43a3ceab2e96a7683e1e80cb5e964e17ef328ab7bb87ee", "46351fc45a51507ad19c709a211e1f841a25c123d0cfe72fd4d3bc1eb22957cd"},
	}
	for _, lang := range []Lang{English, Korean} {
		loopTurn, _ := checked(t, lang, interpreterRun(t, true))
		plainTurn, _ := checked(t, lang, interpreterRun(t, false))
		if len(loopTurn.Items) != 6 || len(plainTurn.Items) != 6 {
			t.Fatalf("%s: %d loop items, %d plain items", lang, len(loopTurn.Items), len(plainTurn.Items))
		}
		got := [2]string{interpreterHash(t, loopTurn.Items[:4]), interpreterHash(t, plainTurn.Items)}
		if got != want[lang] {
			t.Errorf("%s: item bytes changed: %q, want %q", lang, got, want[lang])
		}
	}
}

func TestInterpreterRowNamesWhatRanIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, lang := range []Lang{English, Korean} {
		words := &en
		if lang == Korean {
			words = &ko
		}
		turn, _ := checked(t, lang, interpreterRun(t, true))
		stage, missing := turn.Items[4], turn.Items[5]
		if stage.State != protocol.ItemCompleted || stage.Detail.Interpreter != "python3.12" {
			t.Errorf("%s: credited row: %s, interpreter %q", lang, stage.State, stage.Detail.Interpreter)
		}
		if !strings.Contains(stage.Display.Done, "stage1.py") || !strings.HasSuffix(stage.Display.Done, " · "+interpreterLabel("python3.12")) {
			t.Errorf("%s: credited row does not name the file and what ran it: %q", lang, stage.Display.Done)
		}
		if missing.State != protocol.ItemFailed || missing.Display.Done != words[interpreterMissing].Done || missing.Detail.Interpreter != "" {
			t.Errorf("%s: not-found row: %s %q %q", lang, missing.State, missing.Display.Done, missing.Detail.Interpreter)
		}
		for _, i := range turn.Items[:4] {
			if i.Detail.Interpreter != "" {
				t.Errorf("%s: uncredited row %s carries %q", lang, i.ID, i.Detail.Interpreter)
			}
		}
		plain, _ := checked(t, lang, interpreterRun(t, false))
		for _, i := range plain.Items {
			if i.Detail.Interpreter != "" || i.Display.Done == words[interpreterMissing].Done {
				t.Errorf("%s: a run outside a loop changed: %+v", lang, i)
			}
		}
	}
}

func TestInterpreterLabelAndFile(t *testing.T) {
	for name, want := range map[string]string{"python3.12": "Python 3.12", "python3": "Python 3", "python": "Python",
		"node": "Node.js", "ruby3.3": "Ruby 3.3", "perl5": "Perl 5", "php": "PHP", "pypy3": "pypy3"} {
		if got := interpreterLabel(name); got != want {
			t.Errorf("interpreterLabel(%q) = %q, want %q", name, got, want)
		}
	}
	for argv, want := range map[string]string{"python3 monthly.py": "monthly.py", "python3 -u stage2.py out.csv": "stage2.py",
		"python3 -c print(1)": "", "python3 -m pandas": "", "python3 -": "", "node -e 1": "", "python3": "",
		"python3 -W ignore stage1.py": "stage1.py", "node -r dotenv/config app.js": "app.js", "python3 stage1.py": "stage1.py", "python3 stage1": ""} {
		if got := interpreterFile(strings.Fields(argv)); got != want {
			t.Errorf("interpreterFile(%q) = %q, want %q", argv, got, want)
		}
	}
}
