package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/instancelock"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server/rpc"
)

type Server struct {
	Engine                       *core.Engine
	ConversationIndex            core.ConversationIndex
	Access                       *access.Manager
	Stop                         context.CancelFunc
	Control                      *control.Store
	Logins                       *authflow.Manager
	ClaudeCode                   ClaudeCodeRoute
	Executable, ExecutableSHA256 string
}

func Socket(directory string) string {
	return filepath.Join(directory, "core.sock")
}

func Prepare(directory string) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("inspect data directory: %w", err)
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("data directory must be a private directory (mode 0700)")
	}
	return nil
}

func Listen(directory string) (_ net.Listener, cleanup func() error, err error) {
	if err := Prepare(directory); err != nil {
		return nil, nil, err
	}
	release, err := LockInstance(directory)
	if err != nil {
		return nil, nil, err
	}
	listener, err := bindSocket(Socket(directory))
	if err != nil {
		return nil, nil, errors.Join(err, release())
	}
	return listener, release, nil
}

func LockInstance(directory string) (release func() error, err error) {
	lock, err := instancelock.Open(directory, "core.lock", true)
	if err != nil {
		return nil, fmt.Errorf("open core lock: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("another core owns this data directory: %w", err), lock.Close())
	}
	return lock.Close, nil
}

func ListenPair(directory string) (httpListener, rpcListener net.Listener, cleanup func() error, err error) {
	httpListener, release, err := Listen(directory)
	if err != nil {
		return nil, nil, nil, err
	}
	rpcListener, err = bindSocket(rpc.Socket(directory))
	if err != nil {
		return nil, nil, nil, errors.Join(err, httpListener.Close(), release())
	}
	closeListener := func(l net.Listener) error {
		err := l.Close()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		return err
	}
	return httpListener, rpcListener, func() error { return errors.Join(closeListener(httpListener), closeListener(rpcListener), release()) }, nil
}

func bindSocket(path string) (net.Listener, error) {
	info, err := os.Lstat(path)
	switch {
	case err == nil && info.Mode()&os.ModeSocket != 0:
		peer, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			return nil, errors.Join(fmt.Errorf("socket already in use: %s", path), peer.Close())
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("inspect occupied socket: %w", dialErr)
		}
		current, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !os.SameFile(info, current) {
			return nil, fmt.Errorf("socket changed before bind: %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	case err == nil:
		return nil, fmt.Errorf("core socket path is occupied by a non-socket file")
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen on core socket: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	return listener, nil
}

func (s *Server) Serve(ctx context.Context, listener net.Listener, ready func() error) error {
	if s.Control == nil {
		return errors.Join(control.ErrClosed, listener.Close())
	}
	socket := ""
	if listener.Addr().Network() == "unix" {
		socket = listener.Addr().String()
	}
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	httpServer := &http.Server{Handler: s.handler(runtimeInfo(socket)), ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
		BaseContext: func(net.Listener) context.Context { return serveCtx }}
	shutdownDone := make(chan error, 1)
	go func() {
		<-serveCtx.Done()
		shutdownCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		shutdownDone <- httpServer.Shutdown(shutdownCtx)
	}()
	if listener.Addr().Network() == "unix" {
		if err := s.Engine.StartGoals(listener.Addr().String()); err != nil {
			cancel()
			return errors.Join(err, <-shutdownDone, listener.Close())
		}
	}
	if err := ready(); err != nil {
		cancel()
		return errors.Join(err, <-shutdownDone, listener.Close())
	}
	serveErr := httpServer.Serve(listener)
	cancel()
	shutdownErr := <-shutdownDone
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr)
}

func (s *Server) Handler() http.Handler {
	return s.handler(runtimeInfo(""))
}

func (s *Server) handler(info RuntimeInfo) http.Handler {
	info.Executable, info.ExecutableSHA256 = s.Executable, s.ExecutableSHA256
	if s.Control != nil {
		info.Features = append(info.Features, ClientFeature, OwnerScopeFeature, ClientSetupFeature)
	}
	if s.Logins != nil {
		info.Features = append(info.Features, AuthFeature, LoginBrowserFeature)
	}
	if s.ClaudeCode != nil {
		info.Features = append(info.Features, ClaudeCodeSwitchFeature)
	}
	if s.Engine != nil {
		info.Features = append(info.Features, ModelCatalogFeature)
		info.Features = append(info.Features, ModelRosterFeature)
		info.Features = append(info.Features, ModelDefaultFeature)
		info.Features = append(info.Features, ModelSchedulingFeature)
		info.Features = append(info.Features, ModelOutputLimitFeature)
		info.Features = append(info.Features, RunLimitDefaultsFeature, CompactionDefaultsFeature,
			UserShellFeature, InputHistoryFeature, SessionInterruptFeature, ModelSlotsFeature, WorkspacePathsFeature,
			StreamProgressFeature, GoalStopDetailFeature, GoalRepairAdviceFeature, GoalSlotTasksFeature, GoalChecksFeature, HandoffSummaryFeature, GoalNotesFeature,
			GoalSourceRunsFeature, GoalPolicyErrorFeature, TaskModelSlotsFeature, RunTaskSlotsFeature, ModelSlotAvailabilityFeature, GuardedActionsFeature, TaskContinueFeature,
			GoalLeadDelegationFeature, GoalReadonlyRestartFeature, OwnerQuitFeature, InvestigationCommandsFeature)
		info.Features = append(info.Features, GraphEvidencePlanFeature, GraphAdmissionDiagnosticsFeature,
			WorkspaceIOPagesFeature, CommandOutputRangesFeature, GoalMemoryPurposeFeature,
			SafeFileEditFeature, EvidenceFileRecoveryFeature, GraphEvidenceCeilingFeature, StructuredToolErrorsFeature,
			UnifiedWorkFeature, ImageGenerationFeature, ExecutionEnvironmentFeature, GoalRecoveryReviewFeature, WorkDispositionFeature)
		info.Features = append(info.Features, RunFailureFeature, RunFailureReasonFeature)
		info.Features = append(info.Features, PreviousRunFeature)
		info.Features = append(info.Features, SourceContextFeature)
		info.Features = append(info.Features, SessionRouteChangeFeature)
		info.Features = append(info.Features, SessionRouteRestoreFeature, ProviderStateRetryFeature)
		info.Features = append(info.Features, QuotaStatusFeature)
		info.Features = append(info.Features, RecoveryFeature, RecoveryReleaseFeature)
		info.Features = append(info.Features, DiagnosticsFeature)
		info.Features = append(info.Features, FailureReasonsFeature, DiagnosticBodiesFeature, FailureSummaryFeature)
		info.Features = append(info.Features, SkillsCatalogFeature)
		info.Features = append(info.Features, SkillSelectionFeature, SkillsPackFeature, FolderSkillConsentFeature)
		info.Features = append(info.Features, GoalGraphsFeature)
		info.Features = append(info.Features, GoalWriteScopesFeature)
		info.Features = append(info.Features, BrowserSnapshotFeature, BrowserScreenshotFeature, BrowserLocalQAFeature)
		info.Features = append(info.Features, ProcessLifetimeFeature)
		info.Features = append(info.Features, CompletionAuditFeature)
		info.Features = append(info.Features, HostedSearchFeature)
		if s.Control != nil {
			info.Features = append(info.Features, RunClientFeature, ClientLimitsFeature)
		}
	}
	mux := &authorizedMux{ServeMux: http.NewServeMux(), server: s}
	if s.Engine != nil {
		info.Features = append(info.Features, SessionExportFeature, SessionImportFeature, MemoryRecordsFeature, MemoryBundleFeature)
		info.Features = append(info.Features, MemoryIdentityFeature, MemorySelfLessonsFeature, GoalAARFeature, GoalAARSelfTargetsFeature)
	}
	mux.HandleFunc("GET /v1/sessions/{id}/export", s.exportSession)
	mux.HandleFunc("POST /v1/sessions/import", s.importSession)
	if s.Engine != nil {
		info.Features = append(info.Features, ProposalInboxFeature)
	}
	mux.HandleFunc("GET /v1/proposals", s.proposalInbox)
	mux.HandleFunc("POST /v1/proposals/state", s.changeProposalState)
	current := func() RuntimeInfo {
		live := info
		live.Features = slices.Clone(info.Features)
		if s.Engine != nil && s.ownLogin(provider.Anthropic) != nil {
			live.Features = append(live.Features, ClaudeCodeRouteFeature, ClaudeCodeSteerFeature, ClaudeCodeImagesFeature, LSPImpactFeature, RouteMapFeature, CodeMapFeature, CodeMapQueriesFeature)
		}
		return live
	}
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, current())
	})
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, current())
	})
	mux.HandleFunc("POST /v1/client-sessions", s.registerClient)
	mux.HandleFunc("DELETE /v1/client-sessions/{id}", s.revokeClient)
	mux.HandleFunc("POST /v1/client-sessions/setup", s.setupClient)
	mux.HandleFunc("GET /v1/recovery", s.recovery)
	mux.HandleFunc("POST /v1/recovery/releases", s.releaseRecovery)
	mux.HandleFunc("GET /v1/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		s.diagnostics(w, r, current())
	})
	mux.HandleFunc("GET /v1/diagnostics/bodies/{id}", s.diagnosticBody)
	mux.HandleFunc("GET /v1/diagnostics/failures/summary", s.failureSummary)
	mux.HandleFunc("POST /v1/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, struct{}{})
		s.Stop()
	})
	mux.HandleFunc("POST /v1/runs", s.submit)
	mux.HandleFunc("POST /v1/goals", s.createGoal)
	mux.HandleFunc("GET /v1/goals", s.listGoals)
	mux.HandleFunc("GET /v1/goals/{id}", s.goalStatus)
	mux.HandleFunc("POST /v1/goals/{id}/controls", s.changeGoal)
	mux.HandleFunc("POST /v1/goals/{id}/recovery-review", s.reviewGoalRecovery)
	mux.HandleFunc("GET /v1/goals/{id}/events", s.goalEvents)
	mux.HandleFunc("GET /v1/goals/{id}/activity", s.goalActivity)
	mux.HandleFunc("GET /v1/intents", s.listIntents)
	mux.HandleFunc("POST /v1/intents", s.changeIntent)
	mux.HandleFunc("GET /v1/intents/{id}", s.getIntent)
	mux.HandleFunc("GET /v1/workspaces/inspect", s.inspectWorkspace)
	mux.HandleFunc("GET /v1/workspaces/holds", s.workspaceHolds)
	mux.HandleFunc("GET /v1/workspaces/paths", s.workspacePaths)
	mux.HandleFunc("GET /v1/work/pending", s.pendingWork)
	mux.HandleFunc("GET /v1/usage", s.usage)
	mux.HandleFunc("GET /v1/quota", s.quotaStatus)
	mux.HandleFunc("GET /v1/quota/query", s.quotaQuery)
	mux.HandleFunc("GET /v1/resources", s.resources)
	mux.HandleFunc("GET /v1/scheduler", s.modelScheduling)
	mux.HandleFunc("GET /v1/runs", s.listRuns)
	mux.HandleFunc("GET /v1/runs/{id}", s.status)
	mux.HandleFunc("GET /v1/sessions/labels", s.sessionLabels)
	mux.HandleFunc("POST /v1/sessions/labels", s.changeSessionLabel)
	mux.HandleFunc("GET /v1/runs/{id}/events", s.events)
	mux.HandleFunc("POST /v1/runs/{id}/cancel", s.cancel)
	mux.HandleFunc("POST /v1/runs/{id}/instructions", s.steer)
	mux.HandleFunc("GET /v1/runs/{id}/approvals", s.listApprovals)
	mux.HandleFunc("POST /v1/runs/{id}/approvals", s.decideApproval)
	mux.HandleFunc("GET /v1/runs/{id}/questions", s.listQuestions)
	mux.HandleFunc("POST /v1/runs/{id}/answers", s.answerQuestion)
	mux.HandleFunc("POST /v1/runs/{id}/reviews", s.review)
	mux.HandleFunc("POST /v1/runs/{id}/acceptances", s.accept)
	mux.HandleFunc("GET /v1/runs/{id}/proposals", s.proposalReports)
	mux.HandleFunc("POST /v1/runs/{id}/proposals", s.recordProposals)
	mux.HandleFunc("POST /v1/runs/{id}/lsp-reviews", s.reviewLSPEdit)
	mux.HandleFunc("POST /v1/runs/{id}/lsp-decisions", s.decideLSPEdit)
	mux.HandleFunc("POST /v1/runs/{id}/processes", s.startProcess)
	mux.HandleFunc("POST /v1/runs/{id}/tasks", s.delegateTask)
	mux.HandleFunc("POST /v1/runs/{id}/teams", s.delegateTeam)
	mux.HandleFunc("POST /v1/runs/{id}/graphs", s.submitGraph)
	mux.HandleFunc("GET /v1/runs/{id}/graphs", s.listGraphs)
	mux.HandleFunc("GET /v1/runs/{id}/graphs/{graph}", s.graphStatus)
	mux.HandleFunc("POST /v1/runs/{id}/graphs/{graph}/cancel", s.cancelGraph)
	mux.HandleFunc("GET /v1/runs/{id}/tasks", s.listTasks)
	mux.HandleFunc("GET /v1/runs/{id}/tasks/{task}", s.taskStatus)
	mux.HandleFunc("POST /v1/runs/{id}/tasks/{task}/cancel", s.cancelTask)
	mux.HandleFunc("POST /v1/runs/{id}/task-messages", s.messageTask)
	mux.HandleFunc("GET /v1/memory", s.searchMemory)
	mux.HandleFunc("POST /v1/memory", s.updateMemory)
	mux.HandleFunc("POST /v1/memory/proposals", s.decideMemory)
	mux.HandleFunc("GET /v1/memory/applicability", s.getMemoryApplicability)
	mux.HandleFunc("POST /v1/memory/applicability", s.changeMemoryApplicability)
	mux.HandleFunc("GET /v1/memory/controls", s.getMemoryControl)
	mux.HandleFunc("POST /v1/memory/controls", s.changeMemoryControl)
	mux.HandleFunc("POST /v1/memory/sources/eligibility", s.memorySourceEligibility)
	mux.HandleFunc("GET /v1/memory/{id}", s.getMemory)
	mux.HandleFunc("GET /v1/memory/{id}/history", s.memoryHistory)
	mux.HandleFunc("GET /v1/memory/{id}/sources/{index}", s.memorySource)
	if s.Engine != nil {
		info.Features = append(info.Features, MemoryRecallFeature)
	}
	mux.HandleFunc("POST /v1/memory/gate", s.gateRecall)
	mux.HandleFunc("GET /v1/memory/conversations", s.searchConversations)
	if s.Engine != nil {
		info.Features = append(info.Features, MemoryForgetFeature, MemoryPresumptionFeature, MemoryCompactionFeature,
			MemoryGatePointsFeature, MemoryDetourReturnFeature, MemoryControlsFeature, MemoryApplicabilityFeature)
	}
	mux.HandleFunc("POST /v1/memory/forget", s.forgetMemory)
	mux.HandleFunc("POST /v1/memory/erasures", s.eraseMemory)
	mux.HandleFunc("GET /v1/processes", s.listProcesses)
	mux.HandleFunc("GET /v1/processes/{id}", s.processStatus)
	mux.HandleFunc("GET /v1/processes/{id}/events", s.processEvents)
	mux.HandleFunc("POST /v1/processes/{id}/stdin", s.processInput)
	mux.HandleFunc("GET /v1/processes/{id}/secret-prompt", s.secretPrompt)
	mux.HandleFunc("POST /v1/processes/{id}/secret-input", s.secretInput)
	mux.HandleFunc("GET /v1/processes/{id}/secret-receipts/{request}", s.secretReceipt)
	mux.HandleFunc("POST /v1/processes/{id}/cancel", s.cancelProcess)
	mux.HandleFunc("GET /v1/auth", s.authStatus)
	mux.HandleFunc("GET /v1/auth/changes/{id}", s.authChangeReceipt)
	mux.HandleFunc("GET /v1/auth/claude-code", s.claudeCodeStatus)
	mux.HandleFunc("POST /v1/auth/claude-code", s.changeClaudeCode)
	mux.HandleFunc("POST /v1/auth/logins", s.startLogin)
	mux.HandleFunc("GET /v1/auth/logins/{id}", s.loginStatus)
	mux.HandleFunc("DELETE /v1/auth/logins/{id}", s.cancelLogin)
	mux.HandleFunc("GET /v1/auth/logins/{id}/events", s.loginEvents)
	mux.HandleFunc("GET /v1/models", s.modelInfo)
	mux.HandleFunc("GET /v1/models/catalog", s.modelCatalog)
	mux.HandleFunc("GET /v1/models/roster", s.modelRoster)
	mux.HandleFunc("PUT /v1/models/roster", s.putModelRoster)
	mux.HandleFunc("GET /v1/models/default", s.modelDefault)
	mux.HandleFunc("PUT /v1/models/default", s.putModelDefault)
	mux.HandleFunc("DELETE /v1/models/default", s.deleteModelDefault)
	mux.HandleFunc("GET /v1/models/slots", s.modelSlots)
	mux.HandleFunc("PUT /v1/models/slots", s.putModelSlots)
	mux.HandleFunc("GET /v1/queues", s.queueStatus)
	mux.HandleFunc("POST /v1/queues", s.changeQueue)
	mux.HandleFunc("POST /v1/shell", s.startShell)
	mux.HandleFunc("GET /v1/inputs", s.pastInputs)
	mux.HandleFunc("POST /v1/sessions/interrupt", s.interruptSession)
	mux.HandleFunc("POST /v1/sessions/dequeue", s.dequeueSession)
	mux.HandleFunc("POST /v1/workspaces/quit", s.quitWorkspace)
	mux.HandleFunc("GET /v1/queues/events", s.queueEvents)
	mux.HandleFunc("POST /v1/images", s.putImage)
	mux.HandleFunc("GET /v1/images/{id}", s.getImage)
	mux.HandleFunc("GET /v1/skills", s.listSkills)
	mux.HandleFunc("GET /v1/skills/check", s.checkSkills)
	mux.HandleFunc("POST /v1/skills/reload", s.reloadSkills)
	mux.HandleFunc("GET /v1/skills/packs", s.listSkillPacks)
	mux.HandleFunc("POST /v1/skills/packs", s.changeSkillPacks)
	mux.HandleFunc("GET /v1/skills/folders", s.folderSkills)
	mux.HandleFunc("POST /v1/skills/folders", s.decideFolderSkills)
	mux.HandleFunc("GET /v1/skills/{scope}/{id}", s.getSkill)
	mux.HandleFunc("GET /v1/lsp", s.listLSP)
	mux.HandleFunc("POST /v1/lsp", s.startLSP)
	mux.HandleFunc("GET /v1/lsp/{id}", s.getLSP)
	mux.HandleFunc("DELETE /v1/lsp/{id}", s.stopLSP)
	mux.HandleFunc("POST /v1/lsp/{id}/query", s.queryLSP)
	mux.HandleFunc("GET /v1/drafts", s.getDraft)
	mux.HandleFunc("PUT /v1/drafts", s.putDraft)
	mux.HandleFunc("POST /v1/editors", s.startEditor)
	mux.HandleFunc("GET /v1/editors", s.listEditors)
	mux.HandleFunc("GET /v1/editors/{id}", s.editorStatus)
	mux.HandleFunc("POST /v1/editors/{id}/finish", s.finishEditor)
	mux.HandleFunc("DELETE /v1/editors/{id}", s.discardEditor)
	mux.HandleFunc("POST /v1/processes/{id}/resize", s.resizeProcess)
	mux.HandleFunc("POST /v1/auth", s.authSave)
	mux.HandleFunc("POST /v1/auth/{provider}/refresh", s.authRefresh)
	mux.HandleFunc("DELETE /v1/auth/{provider}/{mode}", s.authDelete)
	return mux
}

func writeJSON[T any](w http.ResponseWriter, status int, value T) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "response encoding failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(append(data, '\n')); err != nil {
		return
	}
}
