// Package engine runs a campaign: pre-checks, notifier isolation, policy
// drafts, the remote baseline lane, correlation sets, resend cohorts, guards,
// drain, cleanup and scoring. It also recovers interrupted campaigns.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/frontoffice"
	"github.com/cmetech/oscar-corrtest/internal/campaign/lane"
	"github.com/cmetech/oscar-corrtest/internal/campaign/monitor"
	"github.com/cmetech/oscar-corrtest/internal/campaign/precheck"
	"github.com/cmetech/oscar-corrtest/internal/campaign/resend"
	"github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
	"github.com/cmetech/oscar-corrtest/internal/campaign/targetops"
	"github.com/cmetech/oscar-corrtest/internal/campaign/workerapi"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/evidence"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/runtime"
	corr "github.com/cmetech/oscar-corrtest/internal/scenario"
)

// MinVersion is the oldest OSCAR build a campaign accepts.
const MinVersion = "26.4.6"

// Fixed engine cadences (spec section 8).
const (
	guardEvery     = 15 * time.Second
	heartbeatEvery = 5 * time.Second
	metricStep     = 15 * time.Second
	maxQueueWait   = 30 * time.Minute
	activationWait = 5 * time.Minute
	correlationRun = "phase_b_dispatch"
)

// Store is the campaign repository subset the engine uses (*sqlite.Database).
type Store interface {
	GetCampaign(ctx context.Context, id string) (domain.Campaign, error)
	AppendCampaignEvent(ctx context.Context, id, typ, level, summary string, detail json.RawMessage, at time.Time) error
	RecentCampaignEvents(ctx context.Context, id string, limit int) ([]domain.CampaignEvent, error)
	FirstCampaignEvent(ctx context.Context, id, typ string) (domain.CampaignEvent, bool, error)
	CampaignEventsAfter(ctx context.Context, id string, afterSeq, limit int) ([]domain.CampaignEvent, error)
	TransitionCampaign(ctx context.Context, id string, next domain.CampaignStatus, at time.Time, summary string) error
	RecordPrecheck(ctx context.Context, id string, r domain.PrecheckResult) error
	LinkCampaignRun(ctx context.Context, campaignID, runID, kind string) error
	RecordMutation(ctx context.Context, m domain.CampaignMutation) (int64, error)
	MarkMutationRestored(ctx context.Context, id int64, at time.Time) error
	OpenMutations(ctx context.Context, campaignID string) ([]domain.CampaignMutation, error)
	CampaignRuns(ctx context.Context, campaignID string) ([]domain.CampaignRunLink, error)
	CompleteCampaign(ctx context.Context, id string, v domain.Verdict, cleanup domain.CleanupStatus, comparable bool, scorecard, report json.RawMessage, at time.Time) error
	SetCampaignCleanup(ctx context.Context, id string, cleanup domain.CleanupStatus, at time.Time, summary string) error
	MarkCampaignCleanupUnknown(ctx context.Context, id string, at time.Time, why string) error
}

// Worker is the controller's view of the remote worker (*workerclient.Client).
type Worker interface {
	// Info reports the worker boot identity recorded before dispatch.
	Info(ctx context.Context) (workerapi.Info, error)
	// Fence stops a lane and refuses later Starts for it in the worker's boot.
	Fence(ctx context.Context, id string) (workerapi.FenceResult, error)
	Start(ctx context.Context, s workerapi.LaneSpec) (workerapi.LaneStatus, error)
	Heartbeat(ctx context.Context, id string) (workerapi.LaneStatus, error)
	Status(ctx context.Context, id string) (workerapi.LaneStatus, error)
	Stop(ctx context.Context, id string) (workerapi.LaneStatus, error)
	ResolveAll(ctx context.Context, id string) (workerapi.ResolveResult, error)
	Ledger(ctx context.Context, id string, w io.Writer) error
}

// Alert is one controller-sent firing alert (cohort member). Resolves are
// never built from it: they are built from History (oscar.BuildHistoryResolve).
type Alert struct {
	Name     string
	Labels   map[string]string
	StartsAt time.Time
}

// Target is the OSCAR-side surface: notifiers, resend policies, the cohort
// route and History. The real implementation binds *oscar.Client.
type Target interface {
	Notifiers(ctx context.Context) ([]targetops.Notifier, error)
	SetNotifier(ctx context.Context, id string, enabled bool) (targetops.Notifier, error)
	// CreateWebhookNotifier and DeleteNotifier manage the delivery-retry dead target.
	CreateWebhookNotifier(ctx context.Context, name, endpoint string) (targetops.Notifier, error)
	DeleteNotifier(ctx context.Context, id string) error
	CreateDraft(ctx context.Context, def targetops.PolicyDefinition, rev int) (targetops.Policy, error)
	Activate(ctx context.Context, id, notifierID, action string, rev int, wait time.Duration) (targetops.Policy, error)
	Deactivate(ctx context.Context, id, notifierID, action string, rev int) (int, error)
	Delete(ctx context.Context, id, notifierID, action string, rev int) (int, error)
	PolicyStatus(ctx context.Context, notifierID, action, policyID string) (targetops.PolicyStatus, error)
	ListPolicies(ctx context.Context, notifierID, action, nameFilter string) ([]targetops.PolicyItem, error)
	// PostAlert sends one alert on the cohort route. status is the HTTP
	// status, 0 when the outcome is unknown (timeout, transport error).
	PostAlert(ctx context.Context, a Alert) (status int, err error)
	// PostAlertGroup sends a prebuilt envelope (a History-built resolve) on
	// the same route, with PostAlert's status semantics.
	PostAlertGroup(ctx context.Context, req oscar.AlertGroupRequest) (status int, err error)
	History(ctx context.Context, campaignRun string, start, end time.Time) ([]oscar.HistoryRecord, error)
	// AlertLimits and SetAlertLimits read and replace the alert ingest rate-limit
	// overrides (the breaker window's queue thresholds).
	AlertLimits(ctx context.Context) (targetops.AlertLimits, error)
	SetAlertLimits(ctx context.Context, rev int, overrides json.RawMessage) (targetops.AlertLimits, error)
}

// SNOW is the PDI surface (*targetops.SNOW).
type SNOW interface {
	OpenCampaignIncidents(ctx context.Context, campaignRun string) ([]targetops.Incident, error)
	OpenCorrTestIncidents(ctx context.Context, pattern, shortToken string) ([]targetops.Incident, error)
	Resolve(ctx context.Context, number, note string) (targetops.Incident, error)
}

// Sink is the receipt capture (*targetops.Sink).
type Sink interface {
	Receipts(ctx context.Context, capture, campaignRun string, since time.Time) ([]targetops.Receipt, error)
}

// Metrics is the PromQL surface (*targetops.Metrics).
type Metrics interface {
	Query(ctx context.Context, promql string, at time.Time) (targetops.Vector, error)
	QueryRange(ctx context.Context, promql string, start, end time.Time, step time.Duration) (targetops.Matrix, error)
	Snapshot(ctx context.Context, queries map[string]string, start, end time.Time, step time.Duration) (json.RawMessage, error)
}

// Deps wires the engine to its collaborators.
type Deps struct {
	managed      *managedDeps
	nativeSender lane.Sender
	Store        Store
	Worker       Worker
	Target       Target
	SNOW         SNOW
	Sink         Sink
	Metrics      Metrics
	Probe        func(ctx context.Context) (targetops.ProbeResult, error)
	// MonitorDefaults are the target's monitor limits (OSC-484); a scenario may override them.
	MonitorDefaults *monitor.Spec
	// Precheck runs the C10 checks (precheck.Run with the real adapter).
	Precheck func(ctx context.Context, s scenario.Scenario) []precheck.Result
	// TaskRuns reads the homelab pack's task runs in [start, end) from the
	// OSCAR task history; nil means not collected.
	TaskRuns func(ctx context.Context, start, end time.Time) ([]targetops.TaskRun, error)
	// Correlate is the runtime's executeScenarioForCampaign.
	Correlate func(ctx context.Context, targetID string, s corr.Scenario, mode string) (domain.Run, error)

	TargetID         string
	IngestURL        string // target base URL the worker lane posts to
	CampaignNotifier string // CAMPAIGN_SINK
	FrontOfficeURL   string
	FrontOfficeHTTP  *http.Client
	FrontOfficeUsers []frontoffice.User
	ObserverDir      string
	ReportDir        string // ledger files; default os.TempDir()
	// ExportRun writes a correlation run's standard bundle (Runtime.ExportRun).
	ExportRun func(ctx context.Context, runID, destination string) (evidence.Result, error)
	// Fingerprint manages fingerprint policies; nil skips the fingerprint lane.
	Fingerprint FingerprintPolicies
	// UserOps runs v4 tasks and reports as a user account; nil leaves those lanes without evidence.
	UserOps UserOps
	// Maintenance is OSCAR's maintenance-mode API as the same user; nil leaves
	// the maintenance lane without evidence.
	Maintenance MaintOps
	// Receivers is the receivers lane's surface; nil leaves it without evidence.
	Receivers ReceiverOps
	// Steps is the step executor's target surface (OSC-492); nil refuses
	// scenarios with steps.
	Steps StepOps
	// laneUnavailable is why lane campaigns cannot run (a missing worker,
	// sink, SNOW or probe credential); step-only scenarios still run (AC-2).
	laneUnavailable error
	// NotifyCampaign reports a terminal campaign (the runtime's Slack line); nil skips it.
	// It must only log failures: the stored verdict and cleanup are already final.
	NotifyCampaign func(ctx context.Context, c domain.Campaign)
}

// Engine implements runtime.CampaignEngine.
type Engine struct {
	d     Deps
	clock lane.Clock
}

var _ runtime.CampaignEngine = (*Engine)(nil)

// CampaignTargetID is the target this engine's campaigns reserve.
func (e *Engine) CampaignTargetID() string { return e.d.TargetID }

// New returns an engine. clock drives every phase, cadence and timestamp.
func New(d Deps, clock lane.Clock) *Engine {
	if d.CampaignNotifier == "" {
		d.CampaignNotifier = "CAMPAIGN_SINK"
	}
	return &Engine{d: d, clock: clock}
}

// run is the state of one campaign execution.
type run struct {
	monoStart    time.Time
	sourceTotals map[string]sourceOffers
	managed      *managedLane
	e            *Engine
	id           string
	s            scenario.Scenario
	opts         runtime.CampaignOptions
	// steps runs a mixed scenario's steps; lanesStopped (set by
	// executeWithSteps) runs the after checks and teardown once the lanes
	// drain, and stepsFailed is its outcome.
	steps        *stepRun
	lanesStopped func()
	stepsFailed  bool
	t0           time.Time
	laneID       string

	comparable bool
	sinkID     string
	notifiers  map[string]string // name -> id

	mu            sync.Mutex
	normalEnd     bool // phases reached the drain start untouched
	stopped       bool // operator Stop
	missing       []string
	openIncidents []string
	incidentsRead bool     // a campaign incident listing succeeded (R4 evidence)
	dirty         []string // cleanup failures that are not open mutations
	corrTickets   corrTicketStats
	corrTicketed  []corrTicket
	trip          string // guard name that tripped
	workerLost    bool
	lastHeartbeat time.Time
	laneState     string // lane state from the last heartbeat
	laneErr       string // lane's last error from the last heartbeat
	laneStopAt    time.Time
	ticketUnknown int
	policies      []*policyState
	resendIncon   string
	cohorts       map[string]*cohortMember // alertname -> member
	corrRuns      []score.CorrRun
	notRun        []string
	plannedCorr   int
	fo            map[string][]score.FOSample
	foDone        chan struct{}       // closed when the front office has stopped
	standing      score.StandingStats // v2 standing pool
	breaker       score.BreakerStats  // v2 forced breaker window
	fp            score.FingerprintStats
	offers        []score.Offer       // controller-lane posts (the offered rate)
	tasks         score.TaskExecStats // v4 on-demand task runs
	reports       score.ReportStats   // v4 alert reports
	laneStarts    []time.Time         // when the paced controller lanes reached full load (offered-rate warm-up)

	maint score.MaintenanceStats // OSC-189 maintenance-mode lane
	rx    score.ReceiverStats    // OSC-207 receivers lane
	foSrc []score.SourceSample   // OSC-207 source filter answers
	mon   []monitor.Sample       // OSC-484 monitor samples, in time order
}

type policyState struct {
	spec       scenario.PolicySpec
	id, name   string
	notifierID string
	rev        int
	active     bool
	activeAt   time.Time
	status     *targetops.PolicyStatus // read at the resend phase end, episodes still open (r.mu)
}

type cohortMember struct {
	alert      Alert
	policy     *policyState
	origin     time.Time
	deliveries []resend.Delivery
	episodes   []score.EscalationEpisode // PolicySpec.Episode cohorts only
	ambiguous  bool
	recorded   bool
}

func (r *run) store() Store   { return r.e.d.Store }
func (r *run) now() time.Time { return r.e.clock.Now().UTC() }

func (r *run) at(name string, end bool) time.Time {
	p := r.s.Phase(name)
	if end {
		return r.t0.Add(p.End)
	}
	return r.t0.Add(p.Start)
}

func (r *run) event(ctx context.Context, typ, level, summary string, detail any) {
	var raw json.RawMessage
	if detail != nil {
		raw, _ = json.Marshal(detail)
	}
	_ = r.store().AppendCampaignEvent(ctx, r.id, typ, level, summary, raw, r.now())
}

func (r *run) transition(ctx context.Context, next domain.CampaignStatus, why string) error {
	return r.store().TransitionCampaign(ctx, r.id, next, r.now(), why)
}

func (r *run) tripped() string { r.mu.Lock(); defer r.mu.Unlock(); return r.trip }

// Run executes a campaign. Drain and cleanup run on a non-cancellable
// context: ctx is cancelled on Stop and on Close, and the stored status
// (STOPPING vs RUNNING) tells them apart.
func (e *Engine) Run(ctx context.Context, id string, o runtime.CampaignOptions) error {
	defer e.notifyFinished(context.WithoutCancel(ctx), id)
	return e.runCampaign(ctx, id, o)
}

// notifyFinished posts once per Run/Recover call that leaves the campaign COMPLETED.
func (e *Engine) notifyFinished(ctx context.Context, id string) {
	if e.d.NotifyCampaign == nil {
		return
	}
	if c, err := e.d.Store.GetCampaign(ctx, id); err == nil && c.Status == domain.CampaignCompleted {
		e.d.NotifyCampaign(ctx, c)
	}
}

func (e *Engine) runCampaign(ctx context.Context, id string, o runtime.CampaignOptions) error {
	if o.Scenario.Steps != nil && o.Scenario.Steps.StepOnly {
		return e.runSteps(ctx, id, o)
	}
	stable := context.WithoutCancel(ctx)
	if e.d.laneUnavailable != nil {
		return e.refuse(stable, id, "lane campaigns unavailable: "+e.d.laneUnavailable.Error())
	}
	r := &run{e: e, id: id, s: o.Scenario, opts: o, laneID: id + "-baseline", cohorts: map[string]*cohortMember{}, fo: map[string][]score.FOSample{}}
	if o.Scenario.Steps != nil { // lanes and steps: the lane phases run inside the executor
		if e.d.Steps == nil {
			return e.refuse(stable, id, "step executor not wired")
		}
		r.steps = newStepRun(e, id, o)
	}
	sc, _ := json.Marshal(o.Scenario)
	if err := e.d.Store.AppendCampaignEvent(stable, id, scenarioEvent, "info", "campaign scenario recorded", sc, r.now()); err != nil {
		return err
	}
	if err := e.d.Store.AppendCampaignEvent(stable, id, bindingEvent, "info", "campaign target binding recorded",
		mustJSON(targetBinding{TargetID: e.d.TargetID, IngestURL: e.d.IngestURL}), r.now()); err != nil {
		return err
	}

	pctx := context.WithValue(context.WithValue(ctx, campaignIDKey{}, id), skipLanesKey{}, o.SkipLanes)
	results := e.d.Precheck(pctx, o.Scenario)
	ok, comparable, reason := precheck.Startable(results, o.Acknowledged)
	// Custom (incl. the smoke) never enters the reference, nor does a run with a lane skipped.
	r.comparable = comparable && !o.Scenario.Custom && len(o.SkipLanes) == 0
	detail, _ := json.Marshal(map[string]any{"results": results, "reason": reason, "comparable": comparable})
	_ = e.d.Store.AppendCampaignEvent(stable, id, precheckEvent, "info", "pre-check results", detail, r.now())
	if err := e.d.Store.RecordPrecheck(stable, id, domain.PrecheckResult{Passed: ok, Detail: detail, At: r.now()}); err != nil {
		return fmt.Errorf("record pre-checks: %w", err)
	}
	if ctx.Err() != nil { // stopped during pre-checks: StopCampaign set INTERRUPTED
		return e.recoverCampaign(stable, id)
	}
	if !ok || o.PrecheckOnly {
		v := domain.VerdictPass
		if !ok {
			v = domain.VerdictInconclusive
		}
		// A pre-check that left a mutation open (the B5 smoke's sink enable)
		// is restored now and reported, so B8 never blocks on it silently.
		cleanup := domain.CleanupNotRequired
		if open, err := e.d.Store.OpenMutations(stable, id); err != nil || len(open) > 0 {
			cleanup = r.cleanup(stable)
		}
		rep, _ := json.Marshal(map[string]any{"precheckOnly": o.PrecheckOnly, "startable": ok, "reason": reason, "results": results})
		return e.d.Store.CompleteCampaign(stable, id, v, cleanup, comparable, nil, rep, r.now())
	}
	if err := r.transition(stable, domain.CampaignRunning, "pre-checks passed"); err != nil {
		return err
	}
	if r.steps != nil {
		return r.executeWithSteps(ctx)
	}
	return r.execute(ctx)
}

const (
	scenarioEvent = "campaign.scenario"
	precheckEvent = "campaign.precheck"
	bindingEvent  = "campaign.binding"
	dispatchEvent = "campaign.dispatch"
)

// Recover drains and cleans up an interrupted campaign with verdict
// INCONCLUSIVE. It never restarts the lane or the cohorts.
func (e *Engine) Recover(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx)
	if c, err := e.d.Store.GetCampaign(ctx, id); err == nil && c.Status == domain.CampaignCompleted {
		return nil // already final and already reported
	}
	defer e.notifyFinished(ctx, id)
	return e.recoverCampaign(ctx, id)
}

func (e *Engine) recoverCampaign(ctx context.Context, id string) error {
	r := &run{e: e, id: id, laneID: id + "-baseline", cohorts: map[string]*cohortMember{}, fo: map[string][]score.FOSample{}}
	c, err := e.d.Store.GetCampaign(ctx, id)
	if err != nil {
		return err
	}
	if c.Status == domain.CampaignCompleted {
		return nil
	}
	if c.Status != domain.CampaignInterrupted && c.Status != domain.CampaignRecovering {
		if err := r.transition(ctx, domain.CampaignInterrupted, "recovery requested"); err != nil {
			return err
		}
	}
	if c.Status != domain.CampaignRecovering {
		if err := r.transition(ctx, domain.CampaignRecovering, "recovering interrupted campaign"); err != nil {
			return err
		}
	}
	r.opts = runtime.CampaignOptions{Trigger: c.Trigger, RunBy: c.RunBy}
	if ev, ok, err := r.store().FirstCampaignEvent(ctx, id, domain.CampaignOptionsEvent); err == nil && ok {
		var rec domain.CampaignRecordedOptions
		if json.Unmarshal(ev.Detail, &rec) == nil {
			r.opts.SkipLanes = rec.SkipLanes // the recovered scorecard still shows a skipped lane
		}
	}
	if s, ok := r.recordedScenario(ctx); ok {
		r.s = s
	}
	if r.s.Steps != nil && r.s.Steps.StepOnly {
		// No lane was ever dispatched: clean up from the journal with no worker call.
		return e.finishSteps(ctx, id, domain.VerdictInconclusive, "interrupted: recovered after restart", nil)
	}
	if e.d.laneUnavailable != nil {
		return fmt.Errorf("recover %s: lane campaigns unavailable: %w", id, e.d.laneUnavailable)
	}
	// T0 is recorded before the lane start; with no T0 the lane never
	// started, so there is no traffic to drain or score (ruling C41).
	if _, err := r.store().RecentCampaignEvents(ctx, id, 1); err != nil {
		return err // never guess "no traffic" from an unreadable event log
	}
	t0, ok := r.recordedT0(ctx)
	boot, dispatched, err := r.recordedDispatch(ctx)
	if err != nil {
		return err
	}
	// A dispatch record or T0 means a Start may have reached the worker: tear
	// nothing down until the worker proves the lane stopped (AC-4, AC-4a).
	if dispatched || ok {
		if err := r.confirmLaneStopped(ctx, boot); err != nil {
			return r.unconfirmed(ctx, "worker shutdown unconfirmed: "+err.Error())
		}
	}
	if err := r.checkBinding(ctx); err != nil {
		return r.unconfirmed(ctx, err.Error())
	}
	if !ok {
		return r.finishAfterDrain(ctx, domain.VerdictInconclusive, "no traffic: interrupted before the lane started")
	}
	r.t0 = t0
	if r.managedOnly() {
		return r.finishAfterDrain(ctx, domain.VerdictInconclusive, "managed lifecycle interrupted")
	}
	return r.finish(ctx, "interrupted: recovered after restart")
}

// Cleanup re-runs cleanup for a COMPLETED campaign (ruling C40): verify and
// close its incidents, then restore every open mutation with read-back. The
// verdict never changes; the cleanup status is recorded with an audit event
// and may move DIRTY to CLEAN. It never sends new firings.
func (e *Engine) Cleanup(ctx context.Context, id string) (domain.CleanupStatus, error) {
	ctx = context.WithoutCancel(ctx)
	c, err := e.d.Store.GetCampaign(ctx, id)
	if err != nil {
		return "", err
	}
	if c.Status != domain.CampaignCompleted {
		return "", fmt.Errorf("campaign %s is %s; cleanup re-runs need COMPLETED", id, c.Status)
	}
	r := &run{e: e, id: id, laneID: id + "-baseline", cohorts: map[string]*cohortMember{}, fo: map[string][]score.FOSample{}}
	if err := r.checkBinding(ctx); err != nil { // AC-1: clean up only the target it ran on
		return "", err
	}
	if s, ok := r.recordedScenario(ctx); ok {
		r.s = s
	}
	if r.s.Steps != nil && r.s.Steps.StepOnly {
		st, _ := newStepRun(e, id, runtime.CampaignOptions{Scenario: r.s}).restoreAll(ctx)
		if err := e.d.Store.SetCampaignCleanup(ctx, id, st, r.now(), fmt.Sprintf("cleanup re-run: %s -> %s", c.Cleanup, st)); err != nil {
			return "", err
		}
		return st, nil
	}
	if t0, ok := r.recordedT0(ctx); ok { // bounds the History read-back
		r.t0 = t0
	}
	if !r.managedOnly() {
		r.closeIncidents(ctx)
	}
	st := r.cleanup(ctx)
	if err := e.d.Store.SetCampaignCleanup(ctx, id, st, r.now(), fmt.Sprintf("cleanup re-run: %s -> %s", c.Cleanup, st)); err != nil {
		return "", err
	}
	return st, nil
}

func (r *run) recordedScenario(ctx context.Context) (scenario.Scenario, bool) {
	var s scenario.Scenario
	ev, ok, err := r.store().FirstCampaignEvent(ctx, r.id, scenarioEvent)
	return s, err == nil && ok && json.Unmarshal(ev.Detail, &s) == nil
}

// recordedT0 reads the campaign.t0 event by type: a recent-events window
// misses it once later events outnumber the window.
func (r *run) recordedT0(ctx context.Context) (time.Time, bool) {
	var d struct{ T0 time.Time }
	ev, ok, err := r.store().FirstCampaignEvent(ctx, r.id, "campaign.t0")
	return d.T0, err == nil && ok && json.Unmarshal(ev.Detail, &d) == nil
}

// execute runs steps 2-9 once the campaign is RUNNING.
func (r *run) execute(ctx context.Context) error {
	stable := context.WithoutCancel(ctx)
	defer func() {
		if r.managed != nil {
			r.managed.peer.Close()
		}
	}()
	if r.managedOnly() {
		sink, err := controlledNotifiers(ctx, r.e.d.Target, r.e.d.CampaignNotifier)
		if err != nil {
			return r.abort(ctx, err.Error())
		}
		r.sinkID = sink
		if err = r.prepareManaged(ctx); err != nil {
			return r.abort(ctx, err.Error())
		}
		r.monoStart = time.Now()
		r.t0 = r.now()
		if err = r.store().AppendCampaignEvent(ctx, r.id, "campaign.t0", "info", "managed lifecycle started", mustJSON(map[string]time.Time{"T0": r.t0}), r.t0); err != nil {
			return r.abort(ctx, err.Error())
		}
		r.managedPhase(ctx)
		if err := r.transition(stable, domain.CampaignDraining, "managed source drain"); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return r.finishAfterDrain(stable, domain.VerdictInconclusive, "managed lifecycle interrupted")
		}
		return r.finishAfterDrain(stable, "", "")
	}
	phaseCtx, stopPhases := context.WithCancel(ctx)
	defer stopPhases()

	for _, step := range []struct {
		name string
		do   func(context.Context) error
	}{{"isolation", r.isolate}, {"policy drafts", r.createDrafts}, {"managed preparation", r.prepareManaged}, {"lane start", r.startLane}} {
		if ctx.Err() != nil { // stopped or closing: never start the next step
			return r.abort(ctx, step.name+" not started")
		}
		if err := step.do(phaseCtx); err != nil {
			r.event(stable, "campaign.error", "error", step.name+" failed: "+err.Error(), nil)
			return r.abort(ctx, step.name+" failed")
		}
	}

	// On Stop, Close or a guard trip, halt the lane the moment phaseCtx ends
	// (within one guard tick), before waiting for in-flight phase work.
	halted := make(chan struct{})
	go func() {
		defer close(halted)
		<-phaseCtx.Done()
		r.mu.Lock()
		normal := r.normalEnd
		r.mu.Unlock()
		if !normal {
			r.haltLane(stable)
		}
	}()

	// The front office runs for the whole 0-150 window (spec 6.1), through
	// drain; Stop, Close or a guard trip end it early. Scoring waits for it.
	foCtx, stopFO := context.WithCancel(ctx)
	r.foDone = make(chan struct{})
	go func() { r.e.clock.SleepUntil(foCtx, r.at("drain", true)); stopFO() }() // campaign clock, not wall time
	go func() { defer close(r.foDone); defer stopFO(); r.frontOffice(foCtx) }()

	var bg sync.WaitGroup
	bg.Add(3)
	go func() { defer bg.Done(); r.heartbeats(phaseCtx) }()
	go func() { defer bg.Done(); r.monitors(phaseCtx) }()
	go func() { defer bg.Done(); r.guards(phaseCtx, func() { stopPhases(); stopFO() }) }()

	var work sync.WaitGroup
	work.Add(10)
	go func() { defer work.Done(); r.managedPhase(phaseCtx) }()
	go func() { defer work.Done(); r.nativeOrdinaryPhase(phaseCtx) }()
	go func() { defer work.Done(); r.correlation(phaseCtx) }()
	go func() { defer work.Done(); r.resendPhase(phaseCtx) }()
	go func() { defer work.Done(); r.standingPhase(phaseCtx) }()    // v2 only
	go func() { defer work.Done(); r.fingerprintPhase(phaseCtx) }() // facet only
	go func() { defer work.Done(); r.taskPhase(phaseCtx) }()        // v4 only
	go func() { defer work.Done(); r.reportPhase(phaseCtx) }()      // v4 only
	go func() { defer work.Done(); r.maintenancePhase(phaseCtx) }() // facet only
	go func() { defer work.Done(); r.receiversPhase(phaseCtx) }()   // facet only
	work.Wait()
	// Firings end at the drain phase start (or earlier on a trip/stop).
	if r.e.clock.SleepUntil(phaseCtx, r.at("drain", false)) {
		r.mu.Lock()
		r.normalEnd = true // the lane must finish its scheduled resolves
		r.mu.Unlock()
	}
	stopPhases()
	bg.Wait()
	<-halted

	if ctx.Err() != nil && r.tripped() == "" {
		c, err := r.store().GetCampaign(stable, r.id)
		if err != nil || c.Status != domain.CampaignStopping {
			// Close: halt our own traffic and leave drain to recovery.
			r.haltLane(stable)
			<-r.foDone
			return errors.New("runtime closing; campaign left for recovery")
		}
	}
	return r.drainAndFinish(stable, ctx.Err() != nil || r.tripped() != "")
}

// abort ends a campaign that failed before traffic: no lane, straight to
// cleanup. A stop (or close) before traffic is INCONCLUSIVE, not ERROR.
func (r *run) abort(ctx context.Context, why string) error {
	stable := context.WithoutCancel(ctx)
	verdict := domain.VerdictError
	if ctx.Err() != nil {
		verdict, why = domain.VerdictInconclusive, "interrupted before traffic"
		if c, err := r.store().GetCampaign(stable, r.id); err == nil && c.Status == domain.CampaignStopping {
			why = "stopped before traffic"
		}
	}
	if err := r.transition(stable, domain.CampaignDraining, why); err != nil {
		return err
	}
	if !r.t0.IsZero() { // the lane start was attempted
		r.resolveLane(stable)
	}
	return r.finishAfterDrain(stable, verdict, why)
}
