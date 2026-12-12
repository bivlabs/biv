//go:build lsp_live

package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLiveCodeMapLanguages(t *testing.T) {
	for _, tc := range []struct {
		language, path, method string
		files                  map[string]string
		line, character        int
		later                  map[string]string
		callers, after         []string
		definitionLine         int
	}{
		{language: "Go", path: "a.go", method: "callers", line: 2, character: 5,
			files: map[string]string{"go.mod": "module example.test/live\n\ngo 1.26.0\n",
				"a.go": "package live\n\nfunc Value() int { return 1 }\n",
				"b.go": "package live\n\nfunc Caller() int { return Value() }\n"},
			later:   map[string]string{"c.go": "package live\n\nfunc Later() int { return Value() }\n"},
			callers: []string{"Caller"}, after: []string{"Caller", "Later"}},
		{language: "Python", path: "a.py", method: "callers", line: 0, character: 4,
			files: map[string]string{"a.py": "def value():\n    return 1\n",
				"b.py": "from a import value\n\n\ndef caller():\n    return value()\n"},
			later:   map[string]string{"c.py": "from a import value\n\n\ndef later():\n    return value()\n"},
			callers: []string{"caller"}, after: []string{"caller", "later"}},
		{language: "TypeScript and JavaScript", path: "a.ts", method: "callers", line: 0, character: 16,
			files: map[string]string{"tsconfig.json": `{"compilerOptions":{"strict":true},"include":["*.ts"]}`,
				"a.ts": "export function value(): number {\n  return 1;\n}\n",
				"b.ts": "import { value } from \"./a\";\n\nexport function caller(): number {\n  return value();\n}\n"},
			later:   map[string]string{"c.ts": "import { value } from \"./a\";\n\nexport function later(): number {\n  return value();\n}\n"},
			callers: []string{"caller"}, after: []string{"caller", "later"}},
		{language: "Rust", path: "src/main.rs", method: "definition", line: 5, character: 12,
			files: map[string]string{"Cargo.toml": "[package]\nname = \"live\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
				"src/main.rs": "fn value() -> i32 {\n    1\n}\n\nfn main() {\n    let _ = value();\n}\n"}},
		{language: "C and C++", path: "a.c", method: "definition", line: 1, character: 24,
			files: map[string]string{"a.c": "int value(void) { return 1; }\nint main(void) { return value(); }\n"}},
		{language: "Swift", path: "main.swift", method: "definition", line: 1, character: 8,
			files: map[string]string{"main.swift": "func value() -> Int { 1 }\nlet x = value()\n"}},
	} {
		t.Run(tc.language, func(t *testing.T) {
			index := slices.IndexFunc(DefaultLanguages, func(l Language) bool { return l.Name == tc.language })
			if _, err := FindServer(DefaultLanguages[index].Server); err != nil {
				t.Skipf("%s is not installed: %v", DefaultLanguages[index].Server, err)
			}
			dir := t.TempDir()
			write := func(files map[string]string) {
				for name, text := range files {
					path := filepath.Join(dir, name)
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			write(tc.files)
			m := New(t.Context())
			t.Cleanup(func() {
				if err := m.Close(); err != nil {
					t.Error(err)
				}
			})
			c := NewCodeMap(m, CodeMapConfig{Languages: DefaultLanguages, Find: FindServer, Now: time.Now,
				Idle: time.Minute, PerWorkspace: 2})
			query := func() Result {
				t.Helper()
				r, err := c.Query(t.Context(), dir, QueryRequest{Method: tc.method, Path: tc.path, Line: tc.line, Character: tc.character})
				if err != nil {
					t.Fatalf("%s %s: %s %v", tc.language, tc.method, r.Payload, err)
				}
				return r
			}
			if tc.method == "definition" {
				r := query()
				var locations []struct {
					Range       textRange `json:"range"`
					TargetRange textRange `json:"targetRange"`
				}
				if json.Unmarshal(r.Payload, &locations) != nil {
					var single struct {
						Range textRange `json:"range"`
					}
					if json.Unmarshal(r.Payload, &single) == nil && string(r.Payload) != "null" {
						locations = append(locations, struct {
							Range       textRange `json:"range"`
							TargetRange textRange `json:"targetRange"`
						}{Range: single.Range})
					}
				}
				if tc.definitionLine < 0 {
					t.Logf("%s answered the definition with %s", tc.language, r.Payload)
					return
				}
				if len(locations) == 0 || locations[0].Range.Start.Line != tc.definitionLine && locations[0].TargetRange.Start.Line != tc.definitionLine {
					t.Fatalf("%s definition: %s", tc.language, r.Payload)
				}
				return
			}
			names := func() []string {
				var calls []struct {
					From struct {
						Name string `json:"name"`
					} `json:"from"`
				}
				r := query()
				if err := json.Unmarshal(r.Payload, &calls); err != nil {
					t.Fatalf("%s callers: %s %v", tc.language, r.Payload, err)
				}
				var got []string
				for _, call := range calls {
					got = append(got, call.From.Name)
				}
				slices.Sort(got)
				return got
			}
			if got := names(); !slices.Equal(got, tc.callers) {
				t.Fatalf("%s callers %v, want %v", tc.language, got, tc.callers)
			}
			write(tc.later)
			if got := names(); !slices.Equal(got, tc.after) {
				t.Fatalf("%s callers after a file was written %v, want %v", tc.language, got, tc.after)
			}
		})
	}
}
