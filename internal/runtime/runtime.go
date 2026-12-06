// Package runtime composes configuration, persistence, artifacts, and application services.
package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/applog"
	"github.com/cmetech/oscar-corrtest/internal/artifact"
	"github.com/cmetech/oscar-corrtest/internal/campaign/worker"
	"github.com/cmetech/oscar-corrtest/internal/compiler"
	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/envfile"
	"github.com/cmetech/oscar-corrtest/internal/evidence"
	"github.com/cmetech/oscar-corrtest/internal/history"
	"github.com/cmetech/oscar-corrtest/internal/operations"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	storage "github.com/cmetech/oscar-corrtest/internal/persistence/sqlite"
	"github.com/cmetech/oscar-corrtest/internal/runner"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

// Readiness is the sanitized initialization state exposed to CLI and HTTP diagnostics.
type Readiness struct {
	Ready        bool   `json:"ready"`
	DatabasePath string `json:"databasePath"`
	Error        string `json:"error,omitempty"`
}

// Diagnostic is the fail-closed target compatibility result used by doctor and runs.
type Diagnostic struct {
	InputPath      string                 `json:"inputPath"`
	InputEndpoint  string                 `json:"inputEndpoint"`
	TargetID       string                 `json:"targetId"`
	APIProfile     string                 `json:"apiProfile"`
	PipelineMode   string                 `json:"pipelineMode"`
	RuleValidation bool                   `json:"ruleValidation"`
	LabelProbe     oscar.LabelProbeResult `json:"labelProbe"`
	Compatible     bool                   `json:"compatible"`
	Detail         string                 `json:"detail,omitempty"`
	OSCARVersion   string                 `json:"oscarVersion"`
	// NotifierWarning says why notifier names went unchecked, when they did.
	NotifierWarning string              `json:"notifierWarning,omitempty"`
	TicketBackend   *TicketBackendCheck `json:"ticketBackend,omitempty"`
}

// TicketBackendCheck reports whether the target's ticket backend can be read.
type TicketBackendCheck struct {
	Kind         string `json:"kind"`
	Reachable    bool   `json:"reachable"`
	CanReadCases bool   `json:"canReadCases"`
	Detail       string `json:"detail,omitempty"`
}

// Runtime owns one process's durable services.
type Runtime struct {
	stateLock  *os.File
	closeOnce  sync.Once
	closeErr   error
	settings   config.Settings
	database   *storage.Database
	history    *history.Service
	artifacts  *artifact.Store
	readiness  Readiness
	version    string
	getenv     func(string) string
	logger     *slog.Logger
	logs       *applog.System
	operations *operations.Controller
	runMu      sync.Mutex
	activeMu   sync.Mutex
	closing    bool
	active     map[string]context.CancelFunc
	runWG      sync.WaitGroup
	rootCtx    context.Context

	hotFixtures  map[string]*hotFixtureWait
	receiptFeeds map[string]*receiptFeed

	campaignEngine CampaignEngine
	worker         *worker.Manager // non-nil only in campaign worker mode
	campaignActive atomic.Bool
	// campaigns maps each active campaign (or recovery/cleanup holder) to its
	// cancel; campaignExclusive marks a holder that takes the target alone.
	// Shared step-only campaigns run side by side (OSC-494). Guarded by activeMu.
	campaigns         map[string]context.CancelFunc
	campaignExclusive bool
	recoveryRetry     time.Duration      // between unconfirmed campaign recoveries
	suiteCancel       context.CancelFunc // running suite, guarded by activeMu
	suitePoll         time.Duration      // how often a suite checks its member campaign
}

// Options supplies process-scoped application dependencies.
type Options struct {
	Environment *envfile.Store
	Logger      *slog.Logger
	Logs        *applog.System
	Operations  *operations.Controller
	// CampaignEngine is optional; without it StartCampaign errors and recovery is skipped.
	CampaignEngine CampaignEngine
}

// Open initializes local state, migrations, artifact storage, and interrupted-run recovery.
func Open(ctx context.Context, settings config.Settings, info version.Info) (*Runtime, error) {
	return OpenWithOptions(ctx, settings, info, Options{})
}

// OpenWithOptions initializes local state with explicit process dependencies.
func OpenWithOptions(ctx context.Context, settings config.Settings, info version.Info, options Options) (*Runtime, error) {
	if settings.DataDir == "" || !filepath.IsAbs(settings.DataDir) {
		return nil, fmt.Errorf("data directory %q must be absolute", settings.DataDir)
	}
	if err := os.MkdirAll(settings.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	// #nosec G302 -- directories require execute permission; 0700 is the restrictive state-directory contract.
	if err := os.Chmod(settings.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("restrict data directory: %w", err)
	}
	stateLock, err := acquireStateLock(settings.DataDir)
	if err != nil {
		return nil, err
	}
	owned := false
	defer func() {
		if !owned {
			_ = stateLock.Close()
		}
	}()
	databasePath := filepath.Join(settings.DataDir, "corrtest.db")
	database, err := storage.Open(ctx, databasePath)
	if err != nil {
		return nil, err
	}
	artifacts, err := artifact.New(settings.DataDir)
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	service := history.New(database, nil, nil)
	getenv := os.Getenv
	if options.Environment != nil {
		getenv = options.Environment.Getenv
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	result := &Runtime{
		settings: settings, stateLock: stateLock, database: database, history: service, artifacts: artifacts,
		readiness: Readiness{Ready: database.Ready() == nil, DatabasePath: databasePath}, version: info.Version, getenv: getenv, logger: logger, logs: options.Logs, operations: options.Operations, rootCtx: ctx, campaignEngine: options.CampaignEngine,
		active: make(map[string]context.CancelFunc), recoveryRetry: time.Minute, suitePoll: time.Second,
	}
	if readyErr := database.Ready(); readyErr != nil {
		result.readiness.Error = readyErr.Error()
		owned = true
		return result, nil
	}
	if _, err := service.RecoverInterruptedRuns(ctx); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("recover interrupted runs: %w", err)
	}
	if err := database.InterruptRunningSuiteRuns(ctx, time.Now().UTC()); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("interrupt suite runs: %w", err)
	}
	if err := result.recoverCampaigns(ctx); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("recover campaigns: %w", err)
	}
	owned = true
	result.logger.InfoContext(ctx, "runtime opened", "ready", result.readiness.Ready, "database_path", databasePath)
	return result, nil
}

// LogSystem returns the process-owned redacted log system when configured.
func (r *Runtime) LogSystem() *applog.System { return r.logs }

// Operations returns the value-safe operator controller when configured.
func (r *Runtime) Operations() *operations.Controller { return r.operations }

// Version returns immutable harness metadata safe to include in request previews.
func (r *Runtime) Version() string { return r.version }

func (r *Runtime) newOSCARClient(target domain.Target, inputPaths ...string) (*oscar.Client, error) {
	inputPath := ""
	if len(inputPaths) > 0 {
		inputPath = inputPaths[0]
	}
	client, err := oscar.New(target, oscar.Options{HarnessVersion: r.version, Getenv: r.getenv, InputPath: inputPath})
	if err != nil {
		r.logger.Warn("OSCAR client initialization failed", "target_id", target.ID, "error", err)
		return nil, err
	}
	r.logger.Debug("OSCAR client initialized", "target_id", target.ID, "api_profile", target.APIProfile)
	return client, nil
}

// PreviewBuiltin compiles an isolated plan without creating a durable run. Its only
// OSCAR call is a read-only notifier lookup when the scenario names notifiers.
func (r *Runtime) PreviewBuiltin(ctx context.Context, targetID, pattern, pipelineMode string) (compiler.Plan, error) {
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return compiler.Plan{}, err
	}
	id, err := domain.NewRunID(rand.Reader)
	if err != nil {
		return compiler.Plan{}, fmt.Errorf("create preview identity: %w", err)
	}
	document, capabilities, _ := r.builtinForTarget(ctx, target, pattern, pipelineMode)
	return compiler.Compile(domain.Run{ID: id.String(), ShortToken: id.Short()}, document, capabilities)
}

// PreviewScenario compiles a strict custom document without persistence. Its only
// OSCAR call is a read-only notifier lookup when the scenario names notifiers.
func (r *Runtime) PreviewScenario(ctx context.Context, targetID string, document scenario.Scenario, pipelineMode string) (compiler.Plan, error) {
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return compiler.Plan{}, err
	}
	id, err := domain.NewRunID(rand.Reader)
	if err != nil {
		return compiler.Plan{}, fmt.Errorf("create preview identity: %w", err)
	}
	notifiers, _ := r.targetNotifiers(ctx, target, document)
	return compiler.Compile(domain.Run{ID: id.String(), ShortToken: id.Short()}, document, compiler.Capabilities{PipelineMode: pipelineMode, Notifiers: notifiers})
}

// ExecuteBuiltin serializes live mutation runs through the same durable runtime used by CLI and UI.
func (r *Runtime) ExecuteBuiltin(ctx context.Context, targetID, pattern, pipelineMode string) (domain.Run, error) {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	if r.campaignActive.Load() {
		return domain.Run{}, ErrCampaignActive
	}
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return domain.Run{}, err
	}
	run, err := r.createReservedRun(ctx, targetID, "")
	if err != nil {
		return domain.Run{}, err
	}
	document, capabilities, notifierWarning := r.builtinForTarget(ctx, target, pattern, pipelineMode)
	plan, err := compiler.Compile(run, document, capabilities)
	if err != nil {
		r.abandonRun(run, err)
		return run, err
	}
	client, err := r.newOSCARClient(target, plan.InputPath)
	if err != nil {
		r.abandonRun(run, err)
		return run, err
	}
	diagnostic := r.diagnose(ctx, client, target, run, plan, pipelineMode)
	diagnostic.NotifierWarning = notifierWarning
	executeErr := r.executePlan(ctx, client, run, plan, diagnostic.snapshot(), true)
	stored, getErr := r.GetRun(context.Background(), run.ID)
	if getErr != nil {
		return run, getErr
	}
	return stored, executeErr
}

// ExecuteScenario runs a strict custom document through the identical safety lifecycle as built-ins.
func (r *Runtime) ExecuteScenario(ctx context.Context, targetID string, document scenario.Scenario, pipelineMode string) (domain.Run, error) {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	if r.campaignActive.Load() {
		return domain.Run{}, ErrCampaignActive
	}
	return r.executeScenarioLocked(ctx, targetID, document, pipelineMode, true)
}

// executeScenarioLocked is ExecuteScenario's body; callers hold runMu and have passed the
// gate, or are the active campaign (which may run several at once).
// standalone is false only for the active campaign: its reservation covers
// its runs and it posts its own notification line.
func (r *Runtime) executeScenarioLocked(ctx context.Context, targetID string, document scenario.Scenario, pipelineMode string, standalone bool) (domain.Run, error) {
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return domain.Run{}, err
	}
	var run domain.Run
	if standalone {
		run, err = r.createReservedRun(ctx, targetID, "")
	} else {
		run, err = r.history.CreateRun(ctx, targetID, "", r.version)
	}
	if err != nil {
		return domain.Run{}, err
	}
	notifiers, notifierWarning := r.targetNotifiers(ctx, target, document)
	plan, err := compiler.Compile(run, document, compiler.Capabilities{PipelineMode: pipelineMode, Notifiers: notifiers})
	if err != nil {
		r.abandonRun(run, err)
		return run, err
	}
	client, err := r.newOSCARClient(target, plan.InputPath)
	if err != nil {
		r.abandonRun(run, err)
		return run, err
	}
	diagnostic := r.diagnose(ctx, client, target, run, plan, pipelineMode)
	diagnostic.NotifierWarning = notifierWarning
	executeErr := r.executePlan(ctx, client, run, plan, diagnostic.snapshot(), standalone)
	stored, getErr := r.GetRun(context.Background(), run.ID)
	if getErr != nil {
		return run, getErr
	}
	return stored, executeErr
}

// StartBuiltin validates and persists a queued run, then executes independently
// from the initiating browser request. The process root context still controls shutdown.
func (r *Runtime) StartBuiltin(ctx context.Context, targetID, pattern, pipelineMode string) (domain.Run, error) {
	if r.campaignActive.Load() {
		return domain.Run{}, ErrCampaignActive
	}
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return domain.Run{}, err
	}
	if _, err := r.PreviewBuiltin(ctx, targetID, pattern, pipelineMode); err != nil {
		return domain.Run{}, err
	}
	client, err := r.newOSCARClient(target)
	if err != nil {
		return domain.Run{}, err
	}
	run, executionCtx, release, err := r.createRegisteredRun(ctx, targetID, "")
	if err != nil {
		return domain.Run{}, err
	}
	document, capabilities, notifierWarning := r.builtinForTarget(ctx, target, pattern, pipelineMode)
	plan, err := compiler.Compile(run, document, capabilities)
	if err != nil {
		r.abandonRun(run, err)
		release()
		return domain.Run{}, err
	}
	go func() {
		defer release()
		r.runMu.Lock()
		defer r.runMu.Unlock()
		diagnostic := r.diagnose(executionCtx, client, target, run, plan, pipelineMode)
		diagnostic.NotifierWarning = notifierWarning
		_ = r.executePlan(executionCtx, client, run, plan, diagnostic.snapshot(), true)
	}()
	return run, nil
}

// StartSavedScenario runs an immutable imported scenario from the browser using
// the same runner and receiver binding as the CLI.
func (r *Runtime) StartSavedScenario(ctx context.Context, targetID, scenarioID, pipelineMode string) (domain.Run, error) {
	item, err := r.database.GetScenario(ctx, scenarioID)
	if err != nil {
		return domain.Run{}, err
	}
	document, err := scenario.Decode(strings.NewReader(item.SourceDocument))
	if err != nil {
		return domain.Run{}, err
	}
	return r.startScenario(ctx, targetID, scenarioID, document, pipelineMode)
}

// StartScenario starts a strict custom document in the background, as the UI
// and the service API do.
func (r *Runtime) StartScenario(ctx context.Context, targetID string, document scenario.Scenario, pipelineMode string) (domain.Run, error) {
	return r.startScenario(ctx, targetID, "", document, pipelineMode)
}

func (r *Runtime) startScenario(ctx context.Context, targetID, scenarioID string, document scenario.Scenario, pipelineMode string) (domain.Run, error) {
	if r.campaignActive.Load() {
		return domain.Run{}, ErrCampaignActive
	}
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return domain.Run{}, err
	}
	preview, err := r.PreviewScenario(ctx, targetID, document, pipelineMode)
	if err != nil {
		return domain.Run{}, err
	}
	client, err := r.newOSCARClient(target, preview.InputPath)
	if err != nil {
		return domain.Run{}, err
	}
	run, executionCtx, release, err := r.createRegisteredRun(ctx, targetID, scenarioID)
	if err != nil {
		return domain.Run{}, err
	}
	notifiers, notifierWarning := r.targetNotifiers(ctx, target, document)
	plan, err := compiler.Compile(run, document, compiler.Capabilities{PipelineMode: pipelineMode, Notifiers: notifiers})
	if err != nil {
		r.abandonRun(run, err)
		release()
		return domain.Run{}, err
	}
	go func() {
		defer release()
		r.runMu.Lock()
		defer r.runMu.Unlock()
		diagnostic := r.diagnose(executionCtx, client, target, run, plan, pipelineMode)
		diagnostic.NotifierWarning = notifierWarning
		_ = r.executePlan(executionCtx, client, run, plan, diagnostic.snapshot(), true)
	}()
	return run, nil
}

// CancelRun requests cancellation for a run owned by this process. The runner
// persists its terminal error and bounded cleanup evidence before it exits.
func (r *Runtime) CancelRun(ctx context.Context, runID string) error {
	run, err := r.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.Status == domain.RunCompleted || run.Status == domain.RunInterrupted {
		return fmt.Errorf("run is already terminal")
	}
	r.activeMu.Lock()
	cancel, ok := r.active[runID]
	r.activeMu.Unlock()
	if !ok {
		return fmt.Errorf("run is not active in this process")
	}
	cancel()
	return nil
}

// targetNotifiers reads the target's notifier names when the document names any.
// nil means unknown: the compiler then skips the notifier check.
// The warning is non-empty when the list could not be read.
func (r *Runtime) targetNotifiers(ctx context.Context, target domain.Target, document scenario.Scenario) ([]string, string) {
	named := false
	for _, item := range document.Cases {
		named = named || len(item.TagForNotifiers)+len(item.SuppressForNotifiers) > 0
	}
	if !named {
		return nil, ""
	}
	client, err := r.newOSCARClient(target)
	if err == nil {
		var names []string
		if names, err = client.NotifierNames(ctx); err == nil {
			return names, ""
		}
	}
	warning := "OSCAR notifier list unavailable; notifier names unchecked: " + err.Error()
	r.logger.Warn(warning, "target_id", target.ID)
	return nil, warning
}

// builtinForTarget swaps the built-in default notifier for one the target has.
func (r *Runtime) builtinForTarget(ctx context.Context, target domain.Target, pattern, pipelineMode string) (scenario.Scenario, compiler.Capabilities, string) {
	document := scenario.Builtin(pattern)
	notifiers, warning := r.targetNotifiers(ctx, target, document)
	return scenario.PreferNotifier(document, notifiers), compiler.Capabilities{PipelineMode: pipelineMode, Notifiers: notifiers}, warning
}

// Doctor performs the same rule-schema and label-survival preflight used by execution.
func (r *Runtime) Doctor(ctx context.Context, targetID, pipelineMode string) (Diagnostic, error) {
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return Diagnostic{}, err
	}
	id, err := domain.NewRunID(rand.Reader)
	if err != nil {
		return Diagnostic{}, err
	}
	run := domain.Run{ID: id.String(), ShortToken: id.Short()}
	plan, err := compiler.Compile(run, scenario.Builtin("flood"), compiler.Capabilities{PipelineMode: pipelineMode})
	if err != nil {
		return Diagnostic{}, err
	}
	client, err := r.newOSCARClient(target)
	if err != nil {
		return Diagnostic{}, err
	}
	result := r.diagnose(ctx, client, target, run, plan, pipelineMode)
	if target.TicketBackend != nil {
		result.TicketBackend = r.checkTicketBackend(ctx, *target.TicketBackend)
	}
	return result, nil
}

func (r *Runtime) checkTicketBackend(ctx context.Context, binding domain.TicketBackendBinding) *TicketBackendCheck {
	check := &TicketBackendCheck{Kind: binding.Kind}
	cases, err := oscar.NewElasticCases(binding, oscar.Options{HarnessVersion: r.version, Getenv: r.getenv})
	if err == nil {
		err = cases.CheckAccess(ctx)
	}
	var machine *oscar.MachineError
	check.Reachable = err == nil || (errors.As(err, &machine) && machine.StatusCode != 0)
	check.CanReadCases = err == nil
	if err != nil {
		check.Detail = err.Error()
	}
	return check
}

// FindTicketCase reads the case OSCAR created in the target's ticket backend.
func (r *Runtime) FindTicketCase(ctx context.Context, targetID string, lookup oscar.CaseLookup, wait time.Duration) (oscar.TicketCase, error) {
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return oscar.TicketCase{}, err
	}
	if target.TicketBackend == nil {
		return oscar.TicketCase{}, fmt.Errorf("target %s has no ticket backend", targetID)
	}
	cases, err := oscar.NewElasticCases(*target.TicketBackend, oscar.Options{HarnessVersion: r.version, Getenv: r.getenv})
	if err != nil {
		return oscar.TicketCase{}, err
	}
	return cases.FindCase(ctx, lookup, wait)
}

func (r *Runtime) diagnose(ctx context.Context, client *oscar.Client, target domain.Target, run domain.Run, plan compiler.Plan, pipelineMode string) Diagnostic {
	result := Diagnostic{TargetID: target.ID, APIProfile: target.APIProfile, PipelineMode: pipelineMode, InputPath: client.InputPath(), InputEndpoint: client.InputEndpoint(), OSCARVersion: oscar.UnknownVersion}
	if err := client.ValidateInputBudget(plan, 30*time.Second); err != nil {
		result.Detail = err.Error()
		return result
	}
	if len(plan.Cases) == 0 {
		result.Detail = "compiled plan contained no validation rule"
		return result
	}
	if client.InputPath() == "ordinary-webhook" {
		rawPlan, err := json.Marshal(plan)
		if err == nil {
			err = r.database.SetOrdinaryPreflightPlan(ctx, run.ID, rawPlan, time.Now().UTC())
		}
		if err != nil {
			result.Detail = "persist ordinary preflight route: " + err.Error()
			return result
		}
	}
	if err := client.ValidateRule(ctx, plan.Cases[0].Rule); err != nil {
		result.Detail = err.Error()
		return result
	}
	result.RuleValidation = true
	probeBudget := 20 * time.Second
	if client.InputPath() == "ordinary-webhook" {
		probeBudget = 60 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeBudget)
	defer cancel()
	var probe oscar.LabelProbeResult
	var err error
	if client.InputPath() == "ordinary-webhook" {
		probe, err = client.ProbeLabelSurvivalRecorded(probeCtx, run.ID, run.ShortToken, func(request oscar.InjectionRequestEvidence) error {
			detail, _ := json.Marshal(map[string]any{"stage": "ordinary_label_probe_or_clear", "request": request})
			recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer recordCancel()
			_, err := r.database.AppendRunEvent(recordCtx, domain.RunEvent{RunID: run.ID, Type: "alert.attempting", Level: "info", OccurredAt: time.Now().UTC(), Summary: "Ordinary diagnostic request recorded before receiver POST", DetailJSON: string(detail)})
			return err
		})
	} else {
		probe, err = client.ProbeLabelSurvival(probeCtx, run.ID, run.ShortToken)
	}
	result.LabelProbe = probe
	if err != nil {
		result.Detail = err.Error()
		return result
	}
	result.Compatible = probe.Accepted && probe.HistoryFound && probe.Fingerprint != "" && len(probe.MissingLabels) == 0
	if !result.Compatible {
		result.Detail = client.InputPath() + " injection/history did not preserve the reserved identity contract"
	} else if probe.CleanupRequired {
		result.Detail = "label probe resolve unconfirmed; " + probe.Fingerprint + " may still be firing"
	}
	return result
}

func (diagnostic Diagnostic) snapshot() runner.CapabilitySnapshot {
	return runner.CapabilitySnapshot{APIProfile: diagnostic.APIProfile, PipelineMode: diagnostic.PipelineMode,
		Ready: diagnostic.RuleValidation, LabelsSurvived: diagnostic.Compatible, Compatibility: diagnostic.Compatible, ReadinessDetail: diagnostic.Detail, OSCARVersion: diagnostic.OSCARVersion, NotifierWarning: diagnostic.NotifierWarning}
}

// Readiness returns the immutable startup readiness snapshot.
func (r *Runtime) Readiness() Readiness { return r.readiness }

// ReadyStatus implements the transport-neutral readiness interface.
func (r *Runtime) ReadyStatus() (bool, string) { return r.readiness.Ready, r.readiness.Error }

// Settings returns non-secret effective settings.
func (r *Runtime) Settings() config.Settings { return r.settings }

// Artifacts returns the traversal-safe local artifact store.
func (r *Runtime) Artifacts() *artifact.Store { return r.artifacts }

// Close cancels active executions, waits for their bounded cleanup, then
// releases the database pool and state-directory ownership exactly once.
func (r *Runtime) Close() error {
	r.closeOnce.Do(func() {
		r.activeMu.Lock()
		r.closing = true
		for _, cancel := range r.active {
			cancel()
		}
		for _, cancel := range r.campaigns {
			cancel()
		}
		if r.suiteCancel != nil {
			r.suiteCancel()
		}
		r.activeMu.Unlock()
		if r.worker != nil {
			r.worker.Shutdown()
		}
		r.runWG.Wait()
		r.closeErr = r.database.Close()
		if err := r.stateLock.Close(); r.closeErr == nil {
			r.closeErr = err
		}
	})
	return r.closeErr
}

// CreateTarget delegates to the shared history service.
func (r *Runtime) CreateTarget(ctx context.Context, input domain.TargetInput) (domain.Target, error) {
	return r.history.CreateTarget(ctx, input)
}

// ListTargets delegates to the shared history service.
func (r *Runtime) ListTargets(ctx context.Context) ([]domain.Target, error) {
	return r.history.ListTargets(ctx)
}

// GetTarget delegates to the shared history service.
func (r *Runtime) GetTarget(ctx context.Context, id string) (domain.Target, error) {
	return r.history.GetTarget(ctx, id)
}

// CreateRun creates a queued durable run without contacting OSCAR.
func (r *Runtime) CreateRun(ctx context.Context, targetID, scenarioID, harnessVersion string) (domain.Run, error) {
	return r.history.CreateRun(ctx, targetID, scenarioID, harnessVersion)
}

// GetRun returns one durable run.
func (r *Runtime) GetRun(ctx context.Context, id string) (domain.Run, error) {
	return r.history.GetRun(ctx, id)
}

// ListRuns returns filtered durable history.
func (r *Runtime) ListRuns(ctx context.Context, filter domain.RunFilter) ([]domain.Run, error) {
	return r.history.ListRuns(ctx, filter)
}

// ListRunEvents returns a durable run timeline.
func (r *Runtime) ListRunEvents(ctx context.Context, id string) ([]domain.RunEvent, error) {
	return r.history.ListRunEvents(ctx, id)
}

// ListArtifactEvidence verifies available files while preserving incomplete manifests.
func (r *Runtime) ListArtifactEvidence(ctx context.Context, runID string) ([]domain.ArtifactEvidence, error) {
	records, err := r.database.ListArtifacts(ctx, runID)
	if err != nil {
		return nil, err
	}
	evidence := make([]domain.ArtifactEvidence, 0, len(records))
	for _, record := range records {
		item := domain.ArtifactEvidence{Artifact: record, Integrity: domain.ArtifactIntegrityPending}
		if record.Availability == domain.ArtifactAvailable {
			integrity, verifyErr := r.artifacts.Verify(ctx, artifact.Manifest{
				RelativePath: record.RelativePath, MIMEType: record.MIMEType, SHA256: record.SHA256, ByteSize: record.ByteSize,
			})
			if verifyErr != nil {
				item.Integrity, item.Error = domain.ArtifactIntegrityError, verifyErr.Error()
			} else {
				switch integrity {
				case artifact.IntegrityValid:
					item.Integrity = domain.ArtifactIntegrityValid
				case artifact.IntegrityMissing:
					item.Integrity = domain.ArtifactIntegrityMissing
				case artifact.IntegrityHashMismatch:
					item.Integrity = domain.ArtifactIntegrityHashMismatch
				}
			}
		}
		evidence = append(evidence, item)
	}
	return evidence, nil
}

// Backup creates a coordinated SQLite snapshot.
func (r *Runtime) Backup(ctx context.Context, destination string) error {
	return r.database.Backup(ctx, destination)
}

// ExportRun writes a portable, self-verifying evidence bundle for a terminal run.
func (r *Runtime) ExportRun(ctx context.Context, runID, destination string) (evidence.Result, error) {
	run, err := r.GetRun(ctx, runID)
	if err != nil {
		return evidence.Result{}, err
	}
	if result, handled, err := r.exportInstalledPack(ctx, run, destination); handled || err != nil {
		return result, err
	}
	events, err := r.ListRunEvents(ctx, runID)
	if err != nil {
		return evidence.Result{}, err
	}
	records, err := r.database.ListArtifacts(ctx, runID)
	if err != nil {
		return evidence.Result{}, err
	}
	attachments := make([]evidence.Attachment, 0, len(records))
	for index, record := range records {
		if record.Availability != domain.ArtifactAvailable {
			return evidence.Result{}, fmt.Errorf("artifact %q is not available for export", record.RelativePath)
		}
		integrity, verifyErr := r.artifacts.Verify(ctx, artifact.Manifest{RelativePath: record.RelativePath, MIMEType: record.MIMEType, SHA256: record.SHA256, ByteSize: record.ByteSize})
		if verifyErr != nil || integrity != artifact.IntegrityValid {
			return evidence.Result{}, fmt.Errorf("artifact %q failed export verification", record.RelativePath)
		}
		content, readErr := os.ReadFile(filepath.Join(r.settings.DataDir, filepath.FromSlash(record.RelativePath)))
		if readErr != nil {
			return evidence.Result{}, fmt.Errorf("read verified artifact: %w", readErr)
		}
		name := fmt.Sprintf("artifact-%02d-%s", index+1, filepath.Base(record.RelativePath))
		if record.Kind == "normalized-oscar-evidence" {
			name = "normalized-evidence.json"
		}
		attachments = append(attachments, evidence.Attachment{Name: name, Content: content, SHA256: record.SHA256, ByteSize: record.ByteSize})
	}
	existingFeed, err := r.existingFeedExport(ctx, run)
	if err != nil {
		return evidence.Result{}, err
	}
	if existingFeed != nil {
		attachments = append(attachments, *existingFeed)
	}
	return evidence.WriteWithArtifacts(ctx, destination, run, events, attachments)
}

// VerifyBundle validates an exported bundle without trusting its filenames or manifest.
func (r *Runtime) VerifyBundle(ctx context.Context, path string) error {
	return evidence.Verify(ctx, path)
}

// RetryCleanup deletes only rules whose exact full-run ownership can be read back.
// It cannot discharge unresolved source input responsibility.
func (r *Runtime) RetryCleanup(ctx context.Context, runID string) (domain.Run, error) {
	run, err := r.GetRun(ctx, runID)
	if err != nil {
		return domain.Run{}, err
	}
	if run.InputPath() == "owned-existing-feed" {
		return run, fmt.Errorf("owned existing-feed requires external reconciliation; generic cleanup cannot discharge source responsibility")
	}
	var plan struct {
		InputPath string `json:"inputPath"`
	}
	_ = json.Unmarshal(run.CompiledPlanJSON, &plan)
	if plan.InputPath == "snmp-load" || plan.InputPath == "snmp-trap" {
		return run, fmt.Errorf("SNMP source outcomes require external reconciliation; generic cleanup cannot discharge UDP responsibility")
	}
	if run.InputPath() == "installed-test-pack" || plan.InputPath == "installed-test-pack" {
		return run, fmt.Errorf("installed test-pack requires external reconciliation; generic cleanup cannot delete installed configuration or discharge source responsibility")
	}
	// Retained registration also blocks cleanup if report/plan metadata is lost.
	if _, err := r.database.ReadInstalledPackSnapshot(ctx, run.ID); err == nil {
		return run, fmt.Errorf("installed test-pack registration forbids generic cleanup")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return run, fmt.Errorf("cannot verify absence of installed test-pack responsibility: %w", err)
	}
	if (run.Status != domain.RunCompleted && run.Status != domain.RunInterrupted) || (run.CleanupStatus != domain.CleanupDirty && run.CleanupStatus != domain.CleanupUnknown) {
		return run, fmt.Errorf("run is not eligible for cleanup retry")
	}
	target, err := r.GetTarget(ctx, run.TargetID)
	if err != nil {
		return run, err
	}
	client, err := r.newOSCARClient(target)
	if err != nil {
		return run, err
	}
	resources, err := r.database.ListResources(ctx, run.ID)
	if err != nil {
		return run, err
	}
	events, err := r.database.ListRunEvents(ctx, run.ID)
	if err != nil {
		return run, err
	}
	var failures []string
	if domain.PossibleAlertInputs(run, events) {
		failures = append(failures, "source input responsibility requires explicit reconciliation; rule-only retry cannot prove cleanup")
	}
	for _, resource := range resources {
		if resource.DeletedAt != nil {
			continue
		}
		if resource.OwnershipToken != run.ID || resource.Kind != "correlation_rule" {
			failures = append(failures, resource.ExternalName+": ownership mismatch")
			continue
		}
		if resource.ExternalID == "" {
			matches, findErr := client.FindRules(ctx, resource.ExternalName)
			if findErr != nil || len(matches) > 1 {
				failures = append(failures, resource.ExternalName+": unresolved create outcome")
				continue
			}
			if len(matches) == 0 {
				if err := r.database.MarkResourceDeleted(ctx, resource.ID, time.Now().UTC()); err != nil {
					failures = append(failures, resource.ExternalName+": ledger update failed")
				}
				continue
			}
			if !ownedRule(matches[0], resource, run.ID) {
				failures = append(failures, resource.ExternalName+": lookalike rule refused")
				continue
			}
			if err := r.database.AdoptResource(ctx, resource.ID, strconv.Itoa(matches[0].ID), time.Now().UTC()); err != nil {
				failures = append(failures, resource.ExternalName+": adoption failed")
				continue
			}
			resource.ExternalID = strconv.Itoa(matches[0].ID)
		}
		id, parseErr := strconv.Atoi(resource.ExternalID)
		if parseErr != nil || id <= 0 {
			failures = append(failures, resource.ExternalName+": invalid external ID")
			continue
		}
		read, readErr := client.GetRule(ctx, id)
		if readErr != nil {
			var machine *oscar.MachineError
			if errors.As(readErr, &machine) && machine.StatusCode == http.StatusNotFound {
				if err := r.database.MarkResourceDeleted(ctx, resource.ID, time.Now().UTC()); err != nil {
					failures = append(failures, resource.ExternalName+": ledger update failed")
				}
				continue
			}
			failures = append(failures, resource.ExternalName+": read-back failed")
			continue
		}
		if !ownedRule(read, resource, run.ID) {
			failures = append(failures, resource.ExternalName+": read-back ownership mismatch")
			continue
		}
		if err := client.DeleteRule(ctx, id); err != nil {
			_ = r.database.MarkResourceCleanupError(ctx, resource.ID, "cleanup retry delete failed")
			failures = append(failures, resource.ExternalName+": delete failed")
			continue
		}
		if err := r.database.MarkResourceDeleted(ctx, resource.ID, time.Now().UTC()); err != nil {
			failures = append(failures, resource.ExternalName+": ledger update failed")
		}
	}
	status := domain.CleanupClean
	summary := "Owned temporary rules were deleted"
	if len(failures) > 0 {
		status, summary = domain.CleanupDirty, "Cleanup retry remains dirty: "+strings.Join(failures, "; ")
	}
	if err := r.database.SetTerminalRunCleanup(ctx, run.ID, status, time.Now().UTC(), summary); err != nil {
		return run, err
	}
	updated, getErr := r.GetRun(ctx, run.ID)
	if len(failures) > 0 {
		return updated, fmt.Errorf("%s", summary)
	}
	return updated, getErr
}

// ImportScenario persists a validated source document once by content digest.
func (r *Runtime) ImportScenario(ctx context.Context, source []byte, document scenario.Scenario) (domain.ScenarioRecord, error) {
	if len(source) == 0 || len(source) > 1<<20 || document.APIVersion != "corrtest.oscar/v1alpha1" || document.Name == "" {
		return domain.ScenarioRecord{}, fmt.Errorf("scenario source is invalid")
	}
	// Re-run the strict decoder so callers cannot pair arbitrary bytes with a parsed value.
	decoded, err := scenario.Decode(bytes.NewReader(source))
	if err != nil || decoded.Name != document.Name || decoded.Pattern != document.Pattern {
		return domain.ScenarioRecord{}, fmt.Errorf("scenario source does not match the validated document")
	}
	digest := sha256.Sum256(source)
	hexDigest := hex.EncodeToString(digest[:])
	if existing, err := r.database.FindScenarioByDigest(ctx, hexDigest); err == nil {
		return existing, nil
	}
	now := time.Now().UTC()
	item := domain.ScenarioRecord{ID: "scn_" + hexDigest[:24], Name: document.Name, APIVersion: document.APIVersion, SourceDocument: string(source), SHA256: hexDigest, CreatedAt: now, UpdatedAt: now}
	if err := r.database.CreateScenario(ctx, item); err != nil {
		return domain.ScenarioRecord{}, err
	}
	return item, nil
}

// ListScenarios returns imported scenario metadata with source content omitted by callers as needed.
func (r *Runtime) ListScenarios(ctx context.Context) ([]domain.ScenarioRecord, error) {
	return r.database.ListScenarios(ctx)
}

// DeleteScenario removes one unused custom scenario from the local catalog.
func (r *Runtime) DeleteScenario(ctx context.Context, id string) error {
	return r.database.DeleteScenario(ctx, id)
}

// PreviewRetention returns at most 500 old runs that are terminal and whose
// independent cleanup state proves local deletion is safe.
func (r *Runtime) PreviewRetention(ctx context.Context, before time.Time) ([]domain.Run, error) {
	if before.IsZero() {
		return nil, fmt.Errorf("retention cutoff is required")
	}
	runs, err := r.ListRuns(ctx, domain.RunFilter{CreatedBefore: &before, Limit: 500})
	if err != nil {
		return nil, err
	}
	eligible := make([]domain.Run, 0, len(runs))
	for _, run := range runs {
		terminal := run.Status == domain.RunCompleted || run.Status == domain.RunInterrupted
		cleanupSafe := run.CleanupStatus == domain.CleanupClean || run.CleanupStatus == domain.CleanupNotRequired
		if terminal && cleanupSafe {
			eligible = append(eligible, run)
		}
	}
	return eligible, nil
}

// ApplyRetention deletes exactly the run IDs returned by the safety preview;
// every artifact is reverified by DeleteRun immediately before deletion.
func (r *Runtime) ApplyRetention(ctx context.Context, before time.Time) ([]string, error) {
	candidates, err := r.PreviewRetention(ctx, before)
	if err != nil {
		return nil, err
	}
	deleted := make([]string, 0, len(candidates))
	for _, run := range candidates {
		if err := r.DeleteRun(ctx, run.ID); err != nil {
			return deleted, fmt.Errorf("retention stopped at run %s: %w", run.ID, err)
		}
		deleted = append(deleted, run.ID)
	}
	return deleted, nil
}

// DeleteRun removes one exact terminal, cleanup-safe run after artifact verification.
func (r *Runtime) DeleteRun(ctx context.Context, runID string) error {
	run, err := r.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if (run.Status != domain.RunCompleted && run.Status != domain.RunInterrupted) || (run.CleanupStatus != domain.CleanupClean && run.CleanupStatus != domain.CleanupNotRequired) {
		return fmt.Errorf("run is active or cleanup is not proven safe")
	}
	records, err := r.database.ListArtifacts(ctx, runID)
	if err != nil {
		return err
	}
	manifests := make([]artifact.Manifest, 0, len(records))
	for _, record := range records {
		if record.Availability != domain.ArtifactAvailable {
			return fmt.Errorf("pending artifact %q prevents run deletion", record.RelativePath)
		}
		manifests = append(manifests, artifact.Manifest{RelativePath: record.RelativePath, MIMEType: record.MIMEType, SHA256: record.SHA256, ByteSize: record.ByteSize})
	}
	staged, err := r.artifacts.StageRunDeletion(ctx, runID, manifests)
	if err != nil {
		return err
	}
	if err := r.database.DeleteTerminalRun(ctx, runID); err != nil {
		if rollbackErr := staged.Rollback(); rollbackErr != nil {
			return fmt.Errorf("delete run: %v; restore evidence: %w", err, rollbackErr)
		}
		return err
	}
	if err := staged.Finalize(); err != nil {
		return fmt.Errorf("run metadata deleted but staged evidence removal failed: %w", err)
	}
	return nil
}

func ownedRule(rule oscar.Rule, resource domain.Resource, runID string) bool {
	return rule.ID > 0 && rule.Name == resource.ExternalName && strings.Contains(rule.Description, "run="+runID)
}

// createRegisteredRun checks the campaign gate, creates the run row and registers it
// as active under one activeMu hold, so a campaign cannot start in between and no
// run row is ever created behind the gate. release unregisters, cancels and calls
// runWG.Done; call it exactly once.
func (r *Runtime) createRegisteredRun(ctx context.Context, targetID, scenarioID string) (domain.Run, context.Context, func(), error) {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	if r.closing {
		return domain.Run{}, nil, nil, fmt.Errorf("runtime is closing")
	}
	if r.campaignActive.Load() {
		return domain.Run{}, nil, nil, ErrCampaignActive
	}
	run, err := r.createReservedRun(ctx, targetID, scenarioID)
	if err != nil {
		return domain.Run{}, nil, nil, err
	}
	executionCtx, cancel := context.WithCancel(r.rootCtx)
	r.active[run.ID] = cancel
	r.runWG.Add(1)
	return run, executionCtx, func() {
		r.activeMu.Lock()
		delete(r.active, run.ID)
		r.activeMu.Unlock()
		cancel()
		r.runWG.Done()
	}, nil
}
