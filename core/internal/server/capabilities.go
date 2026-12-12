package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

const PreparationFeature = "runtime.prepare.v1"
const ClientFeature = "runtime.clients.v1"

const OwnerScopeFeature = "runtime.clients.owner-scope.v1"
const AuthFeature = "runtime.auth.v1"

const ClientSetupFeature = "runtime.client-setup.v1"

const LoginBrowserFeature = "runtime.auth-login-browser.v1"
const ModelSchedulingFeature = "runtime.model-scheduling.v1"
const ModelCatalogFeature = "runtime.models-catalog.v1"
const ModelRosterFeature = "runtime.models-roster.v1"

const ModelDefaultFeature = "runtime.models-default.v1"

const ModelOutputLimitFeature = "runtime.model-output-limit.v1"

const RunLimitDefaultsFeature = "runtime.run-limit-defaults.v1"

const InvestigationCommandsFeature = "runtime.investigation-commands.v1"

const GraphEvidencePlanFeature = "runtime.graph-evidence-plan.v1"
const GraphAdmissionDiagnosticsFeature = "runtime.graph-admission-diagnostics.v1"
const WorkspaceIOPagesFeature = "runtime.workspace-io-pages.v1"
const CommandOutputRangesFeature = "runtime.command-output-ranges.v1"
const GoalMemoryPurposeFeature = "runtime.goal-memory-purpose.v1"
const SafeFileEditFeature = "runtime.safe-file-edit.v1"
const EvidenceFileRecoveryFeature = "runtime.evidence-file-recovery.v1"
const GraphEvidenceCeilingFeature = "runtime.graph-evidence-ceiling.v1"
const StructuredToolErrorsFeature = "runtime.structured-tool-errors.v1"
const UnifiedWorkFeature = "runtime.unified-work.v1"
const ImageGenerationFeature = "runtime.image-generation.v1"
const ExecutionEnvironmentFeature = "runtime.execution-environment.v1"
const GoalRecoveryReviewFeature = "runtime.goal-recovery-review.v1"
const WorkDispositionFeature = "runtime.work-disposition.v1"

const CompactionDefaultsFeature = "runtime.compaction-defaults.v1"

const UserShellFeature = "runtime.user-shell.v1"

const InputHistoryFeature = "runtime.input-history.v1"

const WorkspacePathsFeature = "runtime.workspace-paths.v1"

const StreamProgressFeature = "runtime.stream-progress.v1"

const SessionInterruptFeature = "runtime.session-interrupt.v1"

const OwnerQuitFeature = "runtime.owner-quit.v1"

const RunClientFeature = "runtime.run-client.v1"

const ClientLimitsFeature = "runtime.client-limits.v1"

const ModelSlotsFeature = "runtime.model-slots.v1"

const GoalStopDetailFeature = "runtime.goal-stop-detail.v1"

const GoalRepairAdviceFeature = "runtime.goal-repair-advice.v1"

const GoalSlotTasksFeature = "runtime.goal-slot-tasks.v1"

const GoalChecksFeature = "runtime.goal-checks.v1"

const HandoffSummaryFeature = "runtime.handoff-summary.v1"

const GoalNotesFeature = "runtime.goal-notes.v1"

const GoalSourceRunsFeature = "runtime.goal-source-runs.v1"

const GoalPolicyErrorFeature = "runtime.goal-policy-error.v1"

const TaskModelSlotsFeature = "runtime.task-model-slots.v1"

const RunTaskSlotsFeature = "runtime.run-task-slots.v1"

const ModelSlotAvailabilityFeature = "runtime.model-slot-availability.v1"

const GuardedActionsFeature = "runtime.guarded-actions.v1"

const TaskContinueFeature = "runtime.task-continue.v1"

const GoalLeadDelegationFeature = "runtime.goal-lead-delegation.v1"

const GoalReadonlyRestartFeature = "runtime.goal-readonly-restart.v1"

const RunFailureFeature = "runtime.run-failure.v1"

const RunFailureReasonFeature = "runtime.run-failure-reason.v1"

const SessionRouteChangeFeature = "runtime.session-route-change.v1"

const QuotaStatusFeature = "runtime.quota-status.v1"

const SessionRouteRestoreFeature = "runtime.session-route-restore.v1"

const ProviderStateRetryFeature = "runtime.provider-state-retry.v1"

const ClaudeCodeRouteFeature = "runtime.claude-code-route.v1"

const ClaudeCodeSwitchFeature = "runtime.claude-code-switch.v1"

const ClaudeCodeSteerFeature = "runtime.claude-code-steer.v1"

const ClaudeCodeImagesFeature = "runtime.claude-code-images.v1"

const LSPImpactFeature = "runtime.lsp-impact.v1"

const RouteMapFeature = "runtime.route-map.v1"

const CodeMapFeature = "runtime.code-map.v1"

const CodeMapQueriesFeature = "runtime.code-map-queries.v1"

const PreviousRunFeature = "runtime.previous-run-record.v1"

const SourceContextFeature = "runtime.source-context.v1"

const SessionExportFeature = "runtime.session-export.v1"

const SessionImportFeature = "runtime.session-import.v1"

const MemoryRecordsFeature = "runtime.memory-records.v1"

const MemoryIdentityFeature = "runtime.memory-identity.v1"
const MemorySelfLessonsFeature = "runtime.memory-self-lessons.v1"
const GoalAARFeature = "runtime.goal-aar.v1"
const GoalAARSelfTargetsFeature = "runtime.goal-aar-self-targets.v1"

const MemoryBundleFeature = "runtime.memory-bundle.v1"

const MemoryRecallFeature = "runtime.memory-recall.v1"

const MemoryControlsFeature = "runtime.memory-controls.v1"

const MemoryApplicabilityFeature = "runtime.memory-applicability.v1"

const MemoryForgetFeature = "runtime.memory-forget.v1"

const MemoryPresumptionFeature = "runtime.memory-presumption.v1"

const MemoryCompactionFeature = "runtime.memory-compaction.v1"

const MemoryGatePointsFeature = "runtime.memory-gate-points.v1"

const MemoryDetourReturnFeature = "runtime.memory-detour-return.v1"

const ProposalInboxFeature = "runtime.proposal-inbox.v1"

const GoalGraphsFeature = "runtime.goal-graphs.v1"

const GoalWriteScopesFeature = "runtime.goal-write-scopes.v1"

const BrowserSnapshotFeature = "runtime.browser-snapshot.v1"

const BrowserScreenshotFeature = "runtime.browser-screenshot.v1"

const BrowserLocalQAFeature = "runtime.browser-local-qa.v1"

const ProcessLifetimeFeature = "runtime.process-lifetime.v1"

const CompletionAuditFeature = "runtime.completion-audit.v1"

const HostedSearchFeature = "runtime.hosted-search.v1"

type RuntimeInfo struct {
	Product          string   `json:"product"`
	Version          int      `json:"version"`
	InstanceID       string   `json:"instance_id"`
	PID              int      `json:"pid"`
	Socket           string   `json:"socket,omitempty"`
	Directory        string   `json:"data_dir,omitempty"`
	GoVersion        string   `json:"go_version"`
	Features         []string `json:"features"`
	Executable       string   `json:"executable,omitempty"`
	ExecutableSHA256 string   `json:"executable_sha256,omitempty"`
}

func CurrentExecutable() (path, digest string, err error) {
	path, err = os.Executable()
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "", "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return "", "", err
	}
	return path, hex.EncodeToString(hash.Sum(nil)), nil
}

func runtimeInfo(socket string) RuntimeInfo {
	info := RuntimeInfo{Product: "biv-core", Version: 1, InstanceID: rand.Text(),
		PID: os.Getpid(), Socket: socket, GoVersion: runtime.Version(), Features: []string{}}
	if socket != "" {
		info.Directory = filepath.Dir(socket)
		info.Features = append(info.Features, PreparationFeature)
	}
	return info
}
