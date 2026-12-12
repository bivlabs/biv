package core

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/desktop/desktoptools"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type maskGuardPort struct{}

func (maskGuardPort) Offer(context.Context, extport.Scope, string) ([]extport.Tool, string, error) {
	return nil, "offer", nil
}
func (maskGuardPort) Call(context.Context, extport.Scope, extport.Tool, provider.ToolCall) (string, error) {
	return "", errors.New("unused")
}
func (maskGuardPort) Manage(context.Context, extport.Scope, provider.ToolCall) (string, error) {
	return "", errors.New("unused")
}

type maskGuardTrash struct{}

func (maskGuardTrash) Trash(*os.File, string) error { return errors.New("unused") }

func TestToolMaskKnowsEveryRunLocalTool(t *testing.T) {
	snap := registry.New[registryInputs, tools.Assessment]().Snapshot()
	var err error
	step := func(next toolSnapshot, stepErr error) {
		t.Helper()
		if stepErr != nil {
			t.Fatal(stepErr)
		}
		snap = next
	}
	step(runtools.BindLanguage(snap, func(context.Context, string) error { return nil }))
	step(runtools.BindNameConversation(snap, func(context.Context, string, string) error { return nil }))
	step(runtools.BindChooseModel(snap, func(context.Context, string, modelroster.Ask) (modelroster.ChoiceResult, error) {
		return modelroster.ChoiceResult{}, nil
	}))
	step(runtools.BindPlanPage(snap))
	step(runtools.BindApprovalPreview(snap, func(context.Context, []provider.ToolCall) any { return nil }))
	step(runtools.BindReminders(snap, runtools.ReminderScope{}))
	step(runtools.BindRemoveConversation(snap, runtools.ConversationRemoval{}))
	step(runtools.BindProblemReport(snap, problemReport(problemReportFake{}, Run{})))
	step(runtools.BindPicturesLocal(snap, runtools.PicturesLocalScope{}))
	step(extport.Bind(t.Context(), snap, maskGuardPort{}, extport.Scope{Thread: "guard", Write: true}, extport.History{}, false,
		new(string), func(string, string) error { return nil }))
	step(desktoptools.Bind(snap, &desktoptools.Handlers{}))
	next, _, err := gate.BindBatch(snap, tools.Executor{Policy: tools.Policy{Write: true}}, maskGuardTrash{}, "")
	step(next, err)
	bound, err := snap.Bind(registryInputs{})
	if err != nil {
		t.Fatal(err)
	}
	var added []string
	for _, tool := range bound.Definitions() {
		added = append(added, tool.Name)
	}
	want := slices.Clone(runLocalTools)
	if runtime.GOOS != "darwin" {
		want = slices.DeleteFunc(want, func(name string) bool { return name == "file_batch" })
	}
	slices.Sort(added)
	slices.Sort(want)
	if !slices.Equal(added, want) {
		t.Fatalf("run-local tools %v, list %v", added, want)
	}
	base, err := newToolSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(slices.Clone(runLocalTools), "image_generation") {
		if _, ok := base.Lookup(name); ok {
			t.Fatalf("%s is in the snapshot too", name)
		}
	}
	if _, ok := base.Lookup("search_web"); !ok {
		t.Fatal("search_web is not a built-in")
	}
}
