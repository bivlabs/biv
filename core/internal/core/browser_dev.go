package core

import (
	"context"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/processes"
)

type browserPorts struct {
	open   func(context.Context, browser.OpenRequest) (browser.PageInfo, error)
	act    func(context.Context, string, string, browser.ActRequest) (browser.ActResult, error)
	kind   func(string, string) browser.PageKind
	list   func() []processes.Record
	holder func(context.Context, int, []processes.Record) (processes.Record, error)

	signins signinPorts
}

type signinPorts struct {
	handoff func(ctx context.Context, workspace, runID, reason string, ask func(context.Context, string) (bool, error)) (browser.HandoffResult, error)
	keep    func(ctx context.Context, workspace, runID, site, reason string, ask func(context.Context, string) (bool, error)) (browser.HandoffResult, error)
	list    func() ([]browser.KeptSite, error)
	forget  func(workspace, runID, site string) ([]browser.KeptSite, error)
}

func browserPortsFor(e *Engine) browserPorts {
	if e.browserPorts != nil {
		return *e.browserPorts
	}
	return browserPorts{e.Browser.Open, e.Browser.Act, e.Browser.LivePageKind, e.Processes.List, processes.PortHolder,
		signinPorts{e.Browser.Handoff, e.Browser.KeepSite, e.Browser.KeptSites, e.Browser.ForgetSite}}
}

func restrictedBrowser(run Run) bool {
	return requiresOwnerPairing(run) || run.Request.unattended()
}

func restrictedBrowserReceipt(run Run) bool {
	return requiresOwnerPairing(run) || run.Request.Loop.Version == 1 && run.Request.unattended()
}

type BrowserDevServer struct {
	Origin    string `json:"origin"`
	Port      int    `json:"port"`
	ProcessID string `json:"process_id"`
	PID       int    `json:"pid"`
	RunID     string `json:"run_id"`
}

func devPages(request Request) bool {
	return request.Browser != nil && request.Browser.Allows("dev") && request.Mode == "work" && request.AllowExec
}

func publicActs(request Request) bool {
	return request.Mode == "work" && maskRun(request)
}

func (e *Engine) devServerOwner(ctx context.Context, run Run, port int) (processes.Record, error) {
	ports := browserPortsFor(e)
	e.mu.Lock()
	var candidates []processes.Record
	for _, record := range ports.list() {
		if record.State != processes.Running || record.Owner.Workspace != run.Request.Workspace {
			continue
		}
		if record.Owner.RunID == string(run.ID) {
			candidates = append(candidates, record)
			continue
		}
		active, ok := e.runs[RunID(record.Owner.RunID)]
		if !ok {
			continue
		}
		owner, _ := active.journal.state()
		if taskRoot(owner) == taskRoot(run) ||
			!restrictedBrowser(run) && owner.Request.Goal != nil && run.Request.Goal != nil && owner.Request.Goal.ID == run.Request.Goal.ID {
			candidates = append(candidates, record)
		}
	}
	e.mu.Unlock()
	return ports.holder(ctx, port, candidates)
}

func bindDevServer(ctx context.Context, r runTools, request *browser.OpenRequest, server *BrowserDevServer) error {
	owner, err := r.engine.devServerOwner(ctx, r.run, server.Port)
	if err != nil {
		return err
	}
	server.ProcessID, server.PID, server.RunID = owner.ID, owner.PID, owner.Owner.RunID
	if restrictedBrowser(r.run) {
		request.CheckDevOwner = func(ctx context.Context) error {
			now, err := r.engine.devServerOwner(ctx, r.run, server.Port)
			if err == nil && now.ID != owner.ID {
				return processes.ErrNotOwned
			}
			return err
		}
	}
	return nil
}
