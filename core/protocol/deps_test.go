package protocol

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

var approvedDependencies = map[string]string{}

func TestTheProtocolModuleRequiresOnlyApprovedPinnedModules(t *testing.T) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range goModProblems(string(data), approvedDependencies) {
		t.Error(problem)
	}
	const sdk = "github.com/modelcontextprotocol/go-sdk"
	if p := goModProblems("require "+sdk+" v1.8.0 // indirect", map[string]string{sdk: "v1.8.0"}); len(p) != 1 {
		t.Fatal("the SDK must remain outside the protocol even if listed as approved")
	}
	sample := "module m\n\nrequire example.com/ok v1.2.3\n\nrequire (\n\tgithub.com/bivlabs/biv/core v0.0.0 // indirect\n\texample.com/other v0.1.0\n\texample.com/ok v1.2.4\n)\n\nreplace example.com/ok => ../ok\n"
	got := goModProblems(sample, map[string]string{"example.com/ok": "v1.2.3"})
	if len(got) != 4 {
		t.Fatalf("the check found %d problems in the sample, want 4 (engine, unapproved, wrong pin, replace): %q", len(got), got)
	}
}

func goModProblems(goMod string, approved map[string]string) []string {
	var problems []string
	inBlock := false
	for _, line := range strings.Split(goMod, "\n") {
		f := strings.Fields(strings.SplitN(line, "//", 2)[0])
		switch {
		case len(f) == 0:
			continue
		case f[0] == "replace":
			problems = append(problems, fmt.Sprintf("go.mod %q: screens build this module on its own, so it takes no replace", line))
			continue
		case f[0] == "require" && len(f) == 2 && f[1] == "(":
			inBlock = true
			continue
		case inBlock && f[0] == ")":
			inBlock = false
			continue
		case f[0] == "require" && len(f) == 3:
			f = f[1:]
		case !inBlock:
			continue
		}
		path, version := f[0], f[1]
		switch want, ok := approved[path]; {
		case strings.HasPrefix(path, "github.com/bivlabs/biv/core"):
			problems = append(problems, fmt.Sprintf("go.mod requires %s: screens import this module, so it never pulls in the engine", path))
		case path == "github.com/modelcontextprotocol/go-sdk" || strings.HasPrefix(path, "github.com/modelcontextprotocol/go-sdk/"):
			problems = append(problems, fmt.Sprintf("go.mod requires %s: the MCP guest SDK belongs to the engine only", path))
		case !ok || want != version:
			problems = append(problems, fmt.Sprintf("go.mod requires %s %s: add it to approvedDependencies at that pinned version, with the reason, first", path, version))
		}
	}
	return problems
}
