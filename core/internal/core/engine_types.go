package core

import (
	"context"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/agent/scheduling"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/research"
	"github.com/bivlabs/biv/core/internal/skills"
)

type Engine struct {
	browserPorts   *browserPorts
	computer       desktop.Controller
	toolSnapshot   toolSnapshot
	LSP            *lsp.Manager
	CodeMap        *lsp.CodeMap
	Skills         skills.Catalog
	Roster         modelroster.State
	Quota          quota.Recorder
	Drafts         drafts.Saver
	Images         *images.Store
	Diagnostics    *diagnostics.Store
	Intents        *intents.Store
	Memory         memory.Ledger
	Processes      *processes.Manager
	Research       *research.Reader
	Browser        *browser.Manager
	Policies       *policy.Registry
	mu             sync.Mutex
	config         Config
	memProjects    map[string]string
	memProjectsMu  sync.Mutex
	ctx            context.Context
	cancel         context.CancelFunc
	runs           map[RunID]*activeRun
	stopping       map[folderStopKey]bool
	requests       map[string]RunID
	recovery       recoveryState
	effects        map[RunID]bool
	notices        processNotices
	resultImages   resultImageBox
	graphs         map[string]*graphRun
	effectChanged  chan struct{}
	runsChanged    chan struct{}
	queuesChanged  chan struct{}
	queues         map[string]*followQueue
	goals          map[string]*goalJournal
	recoveryEpoch  string
	goalSocket     string
	closed         bool
	workers        sync.WaitGroup
	scheduler      *scheduling.Scheduler
	routes         *routes.Owner
	eraseKey       []byte
	applicability  memoryApplicabilityState
	windows        modelWindows
	waits          struct{ windowLookup, planRead time.Duration }
	removed        map[RunID]bool
	removalChanged time.Time
}

func ComputerController(e *Engine) *desktop.Controller { return &e.computer }

type ProblemReporter interface {
	WriteProblemReport(ctx context.Context, run Run, args runtools.ProblemReportArgs) (runtools.ProblemReportResult, error)
}

func problemReport(reporter ProblemReporter, run Run) func(context.Context, runtools.ProblemReportArgs) (runtools.ProblemReportResult, error) {
	return func(ctx context.Context, args runtools.ProblemReportArgs) (runtools.ProblemReportResult, error) {
		return reporter.WriteProblemReport(ctx, run, args)
	}
}
