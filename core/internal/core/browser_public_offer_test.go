package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
)

func TestBrowserPublicLoopOffer(t *testing.T) {
	q := Request{Mode: "work", Loop: LoopRequest{Version: 1}, Browser: &browser.Policy{Modes: []string{"fresh"}}}
	for _, name := range []string{"browser_open", "browser_act", "show_in_browser", "browser_handoff"} {
		want, err := os.ReadFile(filepath.Join("testdata", "tool-offers", "attended-browser", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, d := range browserDefinitions(q) {
			if d.Name == name {
				got = d.Description + "\n"
			}
		}
		if got != string(want) {
			t.Fatalf("%s offer:\n%s", name, got)
		}
	}
	q.Unattended = true
	for _, d := range browserDefinitions(q) {
		if d.Name == "browser_act" || d.Name == "show_in_browser" || d.Name == "browser_handoff" {
			t.Fatalf("unattended offer: %s", d.Name)
		}
	}
	q.Unattended, q.Loop.Version = false, 0
	for _, d := range browserDefinitions(q) {
		if d.Name == "browser_handoff" {
			t.Fatal("handoff offered outside loop")
		}
	}
}
