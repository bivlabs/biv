package core

import (
	"strings"
	"testing"
)

func TestLoopChildMode(t *testing.T) {
	q := Request{Mode: "work", AllowWrite: true, AllowExec: true, MaxTasks: 2}
	for _, v := range []int{0, 1} {
		q.Loop.Version = v
		seen := 0
		for _, tool := range taskDefinitions(Run{Request: q}, nil) {
			switch tool.Name {
			case "task_spawn", "task_team", "task_graph":
				seen++
				if strings.Contains(string(tool.Parameters), `"mode":`) != (v == 0) {
					t.Errorf("version %d: %s mode field", v, tool.Name)
				}
			}
		}
		if seen != 3 {
			t.Fatalf("missing schemas: %d", seen)
		}
	}
	for _, tc := range []struct {
		req  TaskRequest
		want string
	}{{TaskRequest{Mode: "work"}, "plan"}, {TaskRequest{AllowExec: true}, "work"}, {TaskRequest{AllowExec: true, Investigation: true}, "plan"}, {TaskRequest{AllowWrite: true}, "work"}, {TaskRequest{AllowMemoryWrite: true}, "work"}} {
		if got := childMode(q, tc.req); got != tc.want {
			t.Errorf("%+v: %s", tc.req, got)
		}
	}
}
