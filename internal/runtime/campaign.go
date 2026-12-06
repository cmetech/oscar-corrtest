package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/lane"
	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/evidence"
	storage "github.com/cmetech/oscar-corrtest/internal/persistence/sqlite"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

// ErrCampaignActive is returned by every other mutation run while a campaign owns the target.
var ErrCampaignActive = errors.New("a campaign is active; other test runs are blocked")

// ErrCampaignNotActive is returned by StopCampaign when the id is not the running campaign.
var ErrCampaignNotActive = errors.New("campaign is not active in this process")

// ErrCampaignNotFound is returned by CampaignStatus for an unknown id.
var ErrCampaignNotFound = errors.New("campaign not found")

var ErrCampaignWorkload = errors.New("invalid effective native workload")

// ErrRecoveryUnconfirmed is returned by CampaignEngine.Recover when it could not
// prove the worker lane stopped or the target binding holds; the campaign stays
// unfinished with cleanup UNKNOWN and recovery is retried.
var ErrRecoveryUnconfirmed = errors.New("campaign recovery unconfirmed")

var ErrCampaignProvenance = errors.New("invalid campaign provenance")

// CampaignEngine executes and recovers campaigns. The real engine arrives in a later task.
//
// Run's ctx is cancelled by StopCampaign and by Runtime.Close. Drain and cleanup
// must therefore run on context.WithoutCancel(ctx). opts carries the full scenario,
// Acknowledged, PrecheckOnly and RunBy.
type CampaignEngine interface {
	Run(ctx context.Context, campaignID string, opts CampaignOptions) error
	Recover(ctx context.Context, campaignID string) error
}

// CampaignOptions describes one campaign start. RunBy is agent|human.
type CampaignOptions struct {
	Scenario        campaignscenario.Scenario
	Trigger         string
	TriggerIdentity string
	RunBy           string
	Acknowledged    []string // advisory IDs
	PrecheckOnly    bool
	Provenance      *domain.CampaignProvenance
	SkipLanes       []string // lanes switched off by option (scenario.SkippableLanes)
	// ScenarioVersion and ScenarioVersionHash identify a saved version (ledger
	// number and file SHA-256); empty means the built-in's Version and Hash.
	ScenarioVersion, ScenarioVersionHash string
	// ReleaseLabel is the OSCAR release under test, YY.M.P[-rcN].
	// shortcut: empty is accepted (no baseline) until OSCAR exposes its version (OSC-489) to fill it in.
	ReleaseLabel string
	// NamePrefix and Labels are set by admission for a shared step-only run:
	// every object it creates carries the prefix, and its alerts and rules
	// carry and match the labels (OSC-494 AC-2).
	NamePrefix string
	Labels     map[string]string
}

// CampaignView is a campaign plus its most recent events, for status endpoints.
type CampaignView struct {
	Campaign domain.Campaign                 `json:"campaign"`
	Events   []domain.CampaignEvent          `json:"events"`
	Scenario *campaignscenario.Scenario      `json:"scenario,omitempty"`
	Options  *domain.CampaignRecordedOptions `json:"options,omitempty"`
}

const campaignViewEvents = 50

// gateCampaign records id and its cancel under activeMu, so the gate and the
// mutation-run registry are checked atomically against each other. An
// exclusive holder needs no other campaign active; a shared one needs no
// exclusive one (OSC-494).
func (r *Runtime) gateCampaign(id string, cancel context.CancelFunc, exclusive bool) error {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	if r.closing {
		return fmt.Errorf("runtime is closing")
	}
	if r.campaignExclusive || (exclusive && len(r.campaigns) > 0) {
		return ErrCampaignActive
	}
	if len(r.active) > 0 {
		return fmt.Errorf("wait for the active run and its cleanup before starting a campaign")
	}
	if r.campaigns == nil {
		r.campaigns = map[string]context.CancelFunc{}
	}
	r.campaigns[id] = cancel
	r.campaignExclusive = exclusive
	r.campaignActive.Store(true)
	r.runWG.Add(1)
	return nil
}

// releaseCampaign removes id from the gate and balances gateCampaign's runWG.Add.
func (r *Runtime) releaseCampaign(id string) {
	defer r.runWG.Done()
	r.activeMu.Lock()
	delete(r.campaigns, id)
	if len(r.campaigns) == 0 {
		r.campaignExclusive = false
		r.campaignActive.Store(false)
	}
	r.activeMu.Unlock()
}

// campaignNamePrefix is the per-run name prefix a shared campaign's owned
// objects carry, and campaignLabels the labels its alerts and rules match on,
// so runs sharing a target cannot touch each other's objects (OSC-494 AC-2).
func campaignNamePrefix(id string) string { return "ct-" + strings.TrimPrefix(id, "camp_") + "-" }

func campaignLabels(id string) map[string]string { return map[string]string{"corrtest_run": id} }

// admitCampaign classifies the campaign's whole execution path and checks it
// against the target before anything is written (AC-4, AC-5): global step
// effects need a disposable target; lanes or any global effect take the
// target alone; owned step-only runs share it.
func (r *Runtime) admitCampaign(ctx context.Context, targetID string, s campaignscenario.Scenario) (campaignscenario.Effects, error) {
	e := campaignscenario.ScenarioEffects(s)
	disposable := false
	if targetID != "" {
		t, err := r.database.GetTarget(ctx, targetID)
		switch {
		case err == nil:
			disposable = t.Disposable
		case !errors.Is(err, storage.ErrNotFound):
			return e, err
		}
	}
	if err := e.Admit(disposable); err != nil {
		return e, fmt.Errorf("%w: target %s", err, targetID)
	}
	return e, nil
}

// StartCampaign persists a PRECHECK campaign and runs the engine in the background.
func (r *Runtime) StartCampaign(ctx context.Context, o CampaignOptions) (domain.Campaign, error) {
	// A custom (saved, edited) workload runs on its own validation; only a
	// workload claiming to be a frozen built-in must match it exactly.
	if o.Scenario.NativeWorkload != nil && !o.Scenario.Custom && !lane.RegisteredWorkload(o.Scenario, o.Scenario.Hash()) {
		return domain.Campaign{}, ErrCampaignWorkload
	}
	if err := validateCampaignProvenance(&o); err != nil {
		return domain.Campaign{}, err
	}
	if err := ValidateReleaseLabel(o.ReleaseLabel); err != nil {
		return domain.Campaign{}, err
	}
	if r.campaignEngine == nil {
		return domain.Campaign{}, errors.New("campaign engine not configured")
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return domain.Campaign{}, fmt.Errorf("create campaign id: %w", err)
	}
	if o.ScenarioVersion == "" {
		o.ScenarioVersion, o.ScenarioVersionHash = o.Scenario.Version, o.Scenario.Hash()
	}
	c := domain.Campaign{
		ID: "camp_" + hex.EncodeToString(raw[:]), ScenarioID: o.Scenario.ID, ScenarioHash: o.Scenario.Hash(), Custom: o.Scenario.Custom,
		ScenarioVersion: o.ScenarioVersion, ScenarioVersionHash: o.ScenarioVersionHash, ReleaseLabel: o.ReleaseLabel,
		Trigger: o.Trigger, RunBy: o.RunBy, TriggerIdentity: o.TriggerIdentity, Status: domain.CampaignPrecheck, StartedAt: time.Now().UTC(),
	}
	targetID := r.campaignTargetID()
	effects, err := r.admitCampaign(ctx, targetID, o.Scenario)
	if err != nil {
		return domain.Campaign{}, err
	}
	rec := domain.CampaignRecordedOptions{
		Acknowledged: o.Acknowledged, PrecheckOnly: o.PrecheckOnly, RunBy: o.RunBy, Provenance: o.Provenance, SkipLanes: o.SkipLanes,
		Effects: effects.Path,
	}
	if _, ok := r.campaignEngine.(TargetSharer); !ok && !effects.Exclusive {
		// The engine runs prechecks and lane preparation for every scenario,
		// so a step-only run cannot share until a step executor runs it.
		effects.Exclusive = true
		rec.Effects = append(rec.Effects, "engine: no step executor; runs exclusive (OSC-492)")
	}
	create := r.database.CreateCampaignReserved
	if !effects.Exclusive {
		create = r.database.CreateCampaignReservedShared
		o.NamePrefix, o.Labels = campaignNamePrefix(c.ID), campaignLabels(c.ID)
		rec.Shared, rec.NamePrefix, rec.Labels = true, o.NamePrefix, o.Labels
	}
	execCtx, cancel := context.WithCancel(r.rootCtx)
	// A synchronous Execute* run holds runMu; refuse rather than queue behind it.
	if !r.runMu.TryLock() {
		cancel()
		return domain.Campaign{}, errors.New("a synchronous run is active")
	}
	r.runMu.Unlock()
	if err := r.gateCampaign(c.ID, cancel, effects.Exclusive); err != nil {
		cancel()
		return domain.Campaign{}, err
	}
	if err := create(ctx, c, targetID); err != nil {
		cancel()
		r.releaseCampaign(c.ID)
		if errors.Is(err, storage.ErrTargetReserved) {
			return domain.Campaign{}, fmt.Errorf("%w: %w", ErrCampaignActive, err)
		}
		return domain.Campaign{}, err
	}
	c.TargetID = targetID
	detail, _ := json.Marshal(rec)
	if err := r.database.AppendCampaignEvent(ctx, c.ID, domain.CampaignOptionsEvent, "info", "campaign options recorded", detail, c.StartedAt); err != nil {
		_ = r.database.TransitionCampaign(context.WithoutCancel(ctx), c.ID, domain.CampaignInterrupted, time.Now().UTC(), "options audit failed")
		cancel()
		r.releaseCampaign(c.ID)
		return domain.Campaign{}, fmt.Errorf("record campaign options: %w", err)
	}
	go func() {
		defer r.releaseCampaign(c.ID)
		defer cancel()
		stable := context.WithoutCancel(execCtx)
		if err := r.campaignEngine.Run(execCtx, c.ID, o); err != nil {
			_ = r.database.AppendCampaignEvent(stable, c.ID, "campaign.error", "error", "campaign engine failed: "+err.Error(), nil, time.Now().UTC())
			// Leave a non-COMPLETED campaign for recovery; invalid transitions (already terminal) are ignored.
			_ = r.database.TransitionCampaign(stable, c.ID, domain.CampaignInterrupted, time.Now().UTC(), "engine stopped before completion")
			return
		}
		r.recordBaseline(stable, c.ID)
	}()
	return c, nil
}

func validateCampaignProvenance(o *CampaignOptions) error {
	if o.PrecheckOnly || !o.Scenario.RequiresComparisonProvenance() {
		if o.Provenance != nil {
			return fmt.Errorf("%w: declarations are for full qualification runs", ErrCampaignProvenance)
		}
		return nil
	}
	if o.Provenance == nil {
		return fmt.Errorf("%w: specify a role, target build, CorrTest build and workload configuration", ErrCampaignProvenance)
	}
	p := *o.Provenance
	p.TargetBuild = strings.TrimSpace(p.TargetBuild)
	p.CorrTestBuild = strings.TrimSpace(p.CorrTestBuild)
	p.WorkloadConfig = strings.TrimSpace(p.WorkloadConfig)
	if p.TargetBuild == "" || p.CorrTestBuild == "" || p.WorkloadConfig == "" {
		return fmt.Errorf("%w: target build, CorrTest build and workload configuration are required", ErrCampaignProvenance)
	}
	if o.Scenario.NativeWorkload.ConfiguredPolicy {
		if p.Role != domain.CampaignConfiguredPolicyReference && p.Role != domain.CampaignConfiguredPolicyCandidate {
			return fmt.Errorf("%w: select a configured-policy role for this scenario", ErrCampaignProvenance)
		}
	} else if p.Role != domain.CampaignPreChangeControl && p.Role != domain.CampaignPostChangeControl {
		return fmt.Errorf("%w: select a pre-change or post-change control role for this scenario", ErrCampaignProvenance)
	}
	o.Provenance = &p
	return nil
}

// StopCampaign always cancels the matching campaign's context. It records STOPPING
// when that transition is legal, INTERRUPTED from PRECHECK. A status-write failure is
// returned after the cancel. The engine must drain and clean up on a detached context.
func (r *Runtime) StopCampaign(ctx context.Context, id string) error {
	r.activeMu.Lock()
	cancel, ok := r.campaigns[id]
	r.activeMu.Unlock()
	if !ok {
		return ErrCampaignNotActive
	}
	c, err := r.database.GetCampaign(ctx, id)
	next := domain.CampaignStopping
	if err == nil && c.Status == domain.CampaignPrecheck {
		next = domain.CampaignInterrupted
	}
	if err == nil && c.Status != next {
		err = r.database.TransitionCampaign(ctx, id, next, time.Now().UTC(), "stop requested")
	}
	cancel()
	return err
}

// CampaignStatus returns a campaign and its recent events.
func (r *Runtime) CampaignStatus(ctx context.Context, id string) (CampaignView, error) {
	c, err := r.database.GetCampaign(ctx, id)
	if errors.Is(err, storage.ErrNotFound) {
		return CampaignView{}, ErrCampaignNotFound
	}
	if err != nil {
		return CampaignView{}, err
	}
	events, err := r.database.RecentCampaignEvents(ctx, id, campaignViewEvents)
	if err != nil {
		return CampaignView{}, err
	}
	view := CampaignView{Campaign: c, Events: events}
	options, found, err := r.database.FirstCampaignEvent(ctx, id, domain.CampaignOptionsEvent)
	if err != nil {
		return CampaignView{}, err
	}
	if found {
		if err := json.Unmarshal(options.Detail, &view.Options); err != nil {
			return CampaignView{}, fmt.Errorf("read campaign options: %w", err)
		}
	}
	ev, ok, err := r.database.FirstCampaignEvent(ctx, id, "campaign.scenario")
	if err != nil {
		return CampaignView{}, err
	}
	if ok {
		var stored campaignscenario.Scenario
		if err = json.Unmarshal(ev.Detail, &stored); err != nil {
			return CampaignView{}, err
		}
		view.Scenario = &stored
	}
	return view, nil
}

// ListCampaigns returns campaigns matching f.
func (r *Runtime) ListCampaigns(ctx context.Context, f domain.CampaignFilter) ([]domain.Campaign, error) {
	return r.database.ListCampaigns(ctx, f)
}

// executeScenarioForCampaign is the engine's internal scenario run: it bypasses
// the campaign gate. It waits out a synchronous run that took runMu before the
// gate closed, then runs without holding runMu: once the gate is set every
// synchronous run (Execute*, StartBuiltin/Scenario, trap checks, existing-feed
// and installed-pack runs) refuses, so runMu only serialized the campaign's
// own runs.
// Campaign runs may now overlap (alerting-day@v4 runs correlation documents
// concurrently); each run's alert, rule and parent names carry its own run
// token, so they cannot match one another (compiler TestParallelRunsAreIsolated).
func (r *Runtime) executeScenarioForCampaign(ctx context.Context, targetID string, s scenario.Scenario, mode string) (domain.Run, error) {
	r.runMu.Lock()
	r.runMu.Unlock()                                              //nolint:staticcheck // a barrier, not a critical section
	return r.executeScenarioLocked(ctx, targetID, s, mode, false) // the campaign posts its own line
}

// recoverCampaigns hands every unfinished campaign to the engine, one at a time,
// holding the gate for the duration. Without an engine nothing is touched.
func (r *Runtime) recoverCampaigns(ctx context.Context) error {
	if r.campaignEngine == nil {
		return nil
	}
	pending, err := r.database.InterruptedCampaigns(ctx)
	if err != nil || len(pending) == 0 {
		return err
	}
	for _, c := range pending {
		if c.Status == domain.CampaignInterrupted {
			continue
		}
		if err := r.database.TransitionCampaign(ctx, c.ID, domain.CampaignInterrupted, time.Now().UTC(), "runtime restarted; handing to recovery"); err != nil {
			return fmt.Errorf("interrupt campaign %s: %w", c.ID, err)
		}
	}
	recoverCtx, cancel := context.WithCancel(r.rootCtx)
	holder := pending[0].ID
	if err := r.gateCampaign(holder, cancel, true); err != nil {
		cancel()
		return err
	}
	go func() {
		defer cancel()
		defer r.releaseCampaign(holder)
		// A recovery that could not prove the worker lane stopped keeps its
		// target reserved and is retried until it can (AC-4a).
		for {
			var retry []domain.Campaign
			for _, c := range pending {
				err := r.campaignEngine.Recover(recoverCtx, c.ID)
				switch {
				case errors.Is(err, ErrRecoveryUnconfirmed):
					r.logger.Warn("campaign recovery unconfirmed; target stays reserved, retrying", "campaign_id", c.ID, "error", err)
					retry = append(retry, c)
				case err != nil:
					r.logger.Error("campaign recovery failed", "campaign_id", c.ID, "error", err)
				default:
					r.recordBaseline(context.WithoutCancel(recoverCtx), c.ID)
				}
			}
			if pending = retry; len(pending) == 0 {
				return
			}
			select {
			case <-recoverCtx.Done():
				return
			case <-time.After(r.recoveryRetry):
			}
		}
	}()
	return nil
}

// CampaignTargeter is implemented by an engine bound to one target.
type CampaignTargeter interface {
	CampaignTargetID() string
}

// TargetSharer is implemented by an engine that runs step-only scenarios
// without lane preparation, so owned step-only runs may share its target
// (OSC-494). The lane engine does not; the step executor (OSC-492) will.
type TargetSharer interface {
	SharesTargets()
}

// campaignTargetID is the target a campaign reserves: the engine's.
func (r *Runtime) campaignTargetID() string {
	if t, ok := r.campaignEngine.(CampaignTargeter); ok {
		return t.CampaignTargetID()
	}
	return ""
}

// createReservedRun creates a correlation run row and its target reservation,
// shared with other correlation runs and refused while a campaign holds the
// target, until the run's cleanup is verified (AC-4f).
func (r *Runtime) createReservedRun(ctx context.Context, targetID, scenarioID string) (domain.Run, error) {
	run, err := r.history.NewRun(targetID, scenarioID, r.version)
	if err != nil {
		return domain.Run{}, err
	}
	// Runs share targets, so a conflict means a campaign holds it.
	if err := r.database.CreateRunReserved(ctx, run); errors.Is(err, storage.ErrTargetReserved) {
		return domain.Run{}, fmt.Errorf("%w: target %s: %v", ErrCampaignActive, targetID, err)
	} else if err != nil {
		return domain.Run{}, err
	}
	return run, nil
}

// abandonRun ends a reserved run that failed before any target activity, so
// it neither stays QUEUED nor keeps its reservation.
func (r *Runtime) abandonRun(run domain.Run, cause error) {
	if err := r.database.AbandonQueuedRun(context.Background(), run.ID, time.Now().UTC(), cause.Error()); err != nil {
		r.logger.Error("abandon queued run failed", "run_id", run.ID, "error", err)
	}
}

// PendingRecovery explains why a standalone CLI run must not start on
// targetID: a reservation held on it, or any unfinished campaign (legacy rows
// carry no target) (AC-6). Empty means none.
func (r *Runtime) PendingRecovery(ctx context.Context, targetID string) (string, error) {
	held, err := r.database.TargetReservations(ctx, targetID)
	if err != nil {
		return "", err
	}
	if len(held) > 0 {
		return fmt.Sprintf("target %s is reserved by %s %s until its cleanup is verified", targetID, held[0].Kind, held[0].OwnerID), nil
	}
	open, err := r.database.InterruptedCampaigns(ctx)
	if err != nil {
		return "", err
	}
	if len(open) > 0 {
		return fmt.Sprintf("campaign %s is %s and awaits recovery by the CorrTest service", open[0].ID, open[0].Status), nil
	}
	return "", nil
}

// CampaignCleaner is implemented by an engine that can re-run cleanup for a
// COMPLETED campaign.
type CampaignCleaner interface {
	Cleanup(ctx context.Context, campaignID string) (domain.CleanupStatus, error)
}

// CleanupCampaign re-runs restore for a COMPLETED campaign's open mutations
// (ruling C40). It holds the campaign gate for the duration, so it is refused
// while any campaign (or mutation run) is active, and nothing starts under it.
func (r *Runtime) CleanupCampaign(ctx context.Context, id string) (domain.CleanupStatus, error) {
	r.activeMu.Lock()
	x, ok := r.campaignEngine.(CampaignCleaner)
	r.activeMu.Unlock()
	if !ok {
		return "", errors.New("campaign cleanup unavailable")
	}
	cctx, cancel := context.WithCancel(r.rootCtx)
	defer cancel()
	if err := r.gateCampaign(id, cancel, true); err != nil {
		return "", err
	}
	defer r.releaseCampaign(id)
	if _, err := r.database.GetCampaign(ctx, id); errors.Is(err, storage.ErrNotFound) {
		return "", ErrCampaignNotFound
	}
	return x.Cleanup(cctx, id)
}

// CampaignExporter is implemented by an engine that can write campaign bundles.
type CampaignExporter interface {
	ExportCampaign(ctx context.Context, campaignID, destination string) (evidence.Result, error)
}

// ExportCampaign writes the evidence bundle of a completed campaign.
func (r *Runtime) ExportCampaign(ctx context.Context, id, destination string) (evidence.Result, error) {
	r.activeMu.Lock()
	e := r.campaignEngine
	r.activeMu.Unlock()
	x, ok := e.(CampaignExporter)
	if !ok {
		return evidence.Result{}, errors.New("campaign export unavailable")
	}
	return x.ExportCampaign(ctx, id, destination)
}
