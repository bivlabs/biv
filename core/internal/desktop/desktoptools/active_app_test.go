package desktoptools_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/desktoptools"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestActiveAppPauseDuringResolve(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "authority")
	if err := control.Initialize(dir); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	token, err := control.ReadOperatorToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	who, err := store.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	var trace struct {
		Updates  []p.ComputerChanged   `json:"updates"`
		Request  p.ComputerPauseParams `json:"request"`
		Reply    p.ComputerResult      `json:"reply"`
		Rejected bool                  `json:"action_rejected"`
		Acts     int                   `json:"helper_actions"`
	}
	trace.Request = p.ComputerPauseParams{RequestKey: "escape", Paused: true}
	trace.Rejected, trace.Acts = desktoptools.ExerciseActiveApp(t, func(s desktop.State) error {
		trace.Updates = append(trace.Updates, p.ComputerChanged{Change: p.Change{Seq: uint64(len(trace.Updates) + 1)}, Computer: service.ComputerReading(s)})
		return nil
	}, func(ctl *desktop.Controller) error {
		c := service.Computer{Controller: ctl}
		var err error
		trace.Reply, err = c.Pause(t.Context(), who, trace.Request)
		return err
	})
	var apps []p.ComputerApp
	for _, u := range trace.Updates {
		if u.Computer.App != nil {
			apps = append(apps, *u.Computer.App)
		}
	}
	if len(apps) != 2 || apps[0] != (p.ComputerApp{Name: "Paper", BundleID: "example.paper"}) ||
		apps[1] != (p.ComputerApp{Name: "Field Notes", BundleID: "example.notes"}) ||
		!trace.Reply.Computer.Paused || trace.Reply.Computer.App != nil || !trace.Rejected || trace.Acts != 0 {
		t.Fatalf("apps=%v pause=%+v rejected=%t acts=%d", apps, trace.Reply.Computer, trace.Rejected, trace.Acts)
	}
	data, err := json.MarshalIndent(trace, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	const path = "../../../protocol/testdata/gate-active-app.json"
	if os.Getenv("BIV_COMPUTER_STATE_RECORDING_UPDATE") == "1" {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(path); err != nil || !bytes.Equal(want, data) {
		t.Fatal("active-app recording differs", err)
	}
}
