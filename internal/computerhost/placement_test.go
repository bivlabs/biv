package computerhost

import (
	"context"
	"errors"
	"go/build"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type placementFake struct {
	out  []byte
	err  error
	path string
	args []string
}

func (f *placementFake) Start(Spec) (Process, error) { return nil, errors.New("not used") }

func (f *placementFake) Output(_ context.Context, path string, args ...string) ([]byte, error) {
	f.path, f.args = path, args
	return f.out, f.err
}

func TestPlacementReturnsWhatTheProgramPrinted(t *testing.T) {
	fake := &placementFake{out: []byte(`{"hosts":[{"bundle_id":"example.term","name":"Example Term"}],"placement":"ok"}` + "\n")}
	got, err := Placement(t.Context(), fake, "/opt/biv/biv-computer")
	want := Where{Placement: "ok", Hosts: []App{{BundleID: "example.term", Name: "Example Term"}}}
	if err != nil || !reflect.DeepEqual(got, want) || fake.path != "/opt/biv/biv-computer" || !slices.Equal(fake.args, []string{"--placement"}) {
		t.Fatalf("got %+v err %v, ran %q %q", got, err, fake.path, fake.args)
	}
	fake.out = []byte(`{"hosts":[],"placement":"multiplexer"}`)
	if got, err := Placement(t.Context(), fake, "p"); err != nil || got.Placement != "multiplexer" || len(got.Hosts) != 0 {
		t.Fatalf("refused: %+v %v", got, err)
	}
	for _, out := range []string{"not json", `{"hosts":[]}`} {
		fake.out = []byte(out)
		if _, err := Placement(t.Context(), fake, "p"); err == nil {
			t.Fatalf("%q accepted", out)
		}
	}
	failed := errors.New("exit status 1")
	fake.out, fake.err = nil, failed
	if _, err := Placement(t.Context(), fake, "p"); !errors.Is(err, failed) {
		t.Fatalf("error %v", err)
	}
}

func TestOnlyTheScreenReachesComputerHost(t *testing.T) {
	const module, self = "github.com/bivlabs/biv/", "github.com/bivlabs/biv/internal/computerhost"
	root := filepath.Join("..", "..")
	reaches := func(start string) bool {
		seen := map[string]bool{}
		queue := []string{start}
		for len(queue) > 0 {
			pkg := queue[0]
			queue = queue[1:]
			if pkg == self {
				return true
			}
			if seen[pkg] {
				continue
			}
			seen[pkg] = true
			info, err := build.ImportDir(filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(pkg, module))), 0)
			if err != nil {
				t.Fatalf("%s: %v", pkg, err)
			}
			for _, imp := range info.Imports {
				if strings.HasPrefix(imp, module) && !strings.HasPrefix(imp, module+"core/") {
					queue = append(queue, imp)
				}
			}
		}
		return false
	}
	if reaches(module + "internal/printturn") {
		t.Fatal("headless runs reach the computer program's starter")
	}
	if !reaches(module + "cmd/biv") {
		t.Fatal("the screen's command does not reach the starter")
	}
}
