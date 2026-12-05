package runtime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// unconfirmedEngine fails recovery with ErrRecoveryUnconfirmed until confirmAt
// attempts, then completes the campaign CLEAN as the real engine would.
type unconfirmedEngine struct {
	r         *Runtime
	target    string
	confirmAt int
	mu        sync.Mutex
	attempts  int
	held      []string // PendingRecovery seen while unconfirmed
}

func (e *unconfirmedEngine) Run(context.Context, string, CampaignOptions) error { return nil }
func (e *unconfirmedEngine) CampaignTargetID() string                           { return e.target }
func (e *unconfirmedEngine) Recover(ctx context.Context, id string) error {
	e.mu.Lock()
	e.attempts++
	n := e.attempts
	e.mu.Unlock()
	if n < e.confirmAt {
		why, _ := e.r.PendingRecovery(ctx, e.target)
		e.mu.Lock()
		e.held = append(e.held, why)
		e.mu.Unlock()
		return ErrRecoveryUnconfirmed
	}
	now := time.Now().UTC()
	for _, s := range []domain.CampaignStatus{domain.CampaignRecovering, domain.CampaignCleaningUp} {
		if err := e.r.database.TransitionCampaign(ctx, id, s, now, "test"); err != nil {
			return err
		}
	}
	return e.r.database.CompleteCampaign(ctx, id, domain.VerdictInconclusive, domain.CleanupClean, false, nil, nil, now)
}

// TestUnconfirmedRecoveryIsRetriedAndHoldsTheTarget is AC-4a and AC-4f: while
// recovery cannot prove worker shutdown the campaign's reservation stays held
// and recovery is retried; only a confirmed, CLEAN recovery releases it.
func TestUnconfirmedRecoveryIsRetriedAndHoldsTheTarget(t *testing.T) {
	dir := t.TempDir()
	r := openCampaignRuntime(t, dir, nil)
	ctx := context.Background()
	c := domain.Campaign{ID: "camp_held", ScenarioID: "alerting-day", Trigger: "cli", RunBy: "agent", Status: domain.CampaignPrecheck, StartedAt: time.Now().UTC()}
	if err := r.database.CreateCampaignReserved(ctx, c, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := r.database.TransitionCampaign(ctx, c.ID, domain.CampaignRunning, time.Now().UTC(), "x"); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = openCampaignRuntime(t, dir, nil)
	r.recoveryRetry = 5 * time.Millisecond
	e := &unconfirmedEngine{r: r, target: "t1", confirmAt: 3}
	if err := r.EnableCampaignEngine(ctx, e); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); r.campaignActive.Load() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond) // the gate is held until recovery is confirmed
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if e.attempts != 3 {
		t.Fatalf("recovery attempts %d, want 3", e.attempts)
	}
	for _, why := range e.held {
		if !strings.Contains(why, "camp_held") {
			t.Fatalf("target not held while unconfirmed: %q", why)
		}
	}
	r = openCampaignRuntime(t, dir, nil)
	defer r.Close()
	if why, err := r.PendingRecovery(ctx, "t1"); err != nil || why != "" {
		t.Fatalf("after confirmed CLEAN recovery: %q %v", why, err)
	}
}

// TestReservationsGateCampaignsAndRuns is AC-4f and AC-6: a campaign whose
// cleanup is unverified keeps its target from correlation runs and standalone
// CLI runs; once CLEAN, a correlation run reserves the target, which keeps a
// campaign out until that run's cleanup is verified.
func TestReservationsGateCampaignsAndRuns(t *testing.T) {
	ctx := context.Background()
	r := openCampaignRuntime(t, t.TempDir(), nil)
	defer r.Close()
	target, err := r.CreateTarget(ctx, domain.TargetInput{DisplayName: "Lab", BaseURL: "https://oscar.example", APIProfile: "public-v1"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	c := domain.Campaign{ID: "camp_dirty", ScenarioID: "s", Trigger: "cli", RunBy: "agent", Status: domain.CampaignPrecheck, StartedAt: now}
	if err := r.database.CreateCampaignReserved(ctx, c, target.ID); err != nil {
		t.Fatal(err)
	}
	for _, s := range []domain.CampaignStatus{domain.CampaignRunning, domain.CampaignDraining, domain.CampaignCleaningUp} {
		if err := r.database.TransitionCampaign(ctx, c.ID, s, now, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.database.CompleteCampaign(ctx, c.ID, domain.VerdictPass, domain.CleanupDirty, false, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if why, _ := r.PendingRecovery(ctx, target.ID); !strings.Contains(why, "camp_dirty") {
		t.Fatalf("standalone gate: %q", why)
	}
	if _, _, _, err := r.createRegisteredRun(ctx, target.ID, ""); !errors.Is(err, ErrCampaignActive) || !strings.Contains(err.Error(), "camp_dirty") {
		t.Fatalf("run beside a DIRTY campaign: %v", err)
	}
	if err := r.database.SetCampaignCleanup(ctx, c.ID, domain.CleanupClean, now, "retry"); err != nil {
		t.Fatal(err)
	}
	run, _, release, err := r.createRegisteredRun(ctx, target.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if why, _ := r.PendingRecovery(ctx, target.ID); !strings.Contains(why, run.ID) {
		t.Fatalf("run reservation not held: %q", why)
	}
	r.campaignEngine = &unconfirmedEngine{r: r, target: target.ID}
	if _, err := r.StartCampaign(ctx, CampaignOptions{Trigger: "cli", RunBy: "agent"}); !errors.Is(err, ErrCampaignActive) || !strings.Contains(err.Error(), run.ID) {
		t.Fatalf("campaign beside an unfinished run: %v", err)
	}
}

// TestPendingRecoveryReportsLegacyUnfinishedCampaign is AC-6 with a ledger
// upgraded from before OSC-493: an unfinished campaign has no reservation but
// still blocks a standalone run until the service recovers it.
func TestPendingRecoveryReportsLegacyUnfinishedCampaign(t *testing.T) {
	ctx := context.Background()
	r := openCampaignRuntime(t, t.TempDir(), nil)
	defer r.Close()
	if err := r.database.CreateCampaign(ctx, domain.Campaign{ID: "camp_legacy", ScenarioID: "s", Trigger: "cli", RunBy: "agent", Status: domain.CampaignRunning, StartedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if why, err := r.PendingRecovery(ctx, "any"); err != nil || !strings.Contains(why, "camp_legacy") {
		t.Fatalf("legacy unfinished campaign: %q %v", why, err)
	}
}

// TestPreActivityFailureReleasesTheRun: a run whose OSCAR client cannot be
// built never touched the target, so it ends INTERRUPTED with cleanup
// NOT_REQUIRED and frees its reservation instead of staying QUEUED.
func TestPreActivityFailureReleasesTheRun(t *testing.T) {
	ctx := context.Background()
	r := openCampaignRuntime(t, t.TempDir(), nil)
	defer r.Close()
	target, err := r.CreateTarget(ctx, domain.TargetInput{DisplayName: "Lab", BaseURL: "https://oscar.example", APIProfile: "public-v1",
		Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "OSC493_UNSET_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := r.ExecuteBuiltin(ctx, target.ID, "flood", "")
	if err == nil || run.ID == "" {
		t.Fatalf("want a client failure after the run was created: run=%q err=%v", run.ID, err)
	}
	got, err := r.GetRun(ctx, run.ID)
	if err != nil || got.Status != domain.RunInterrupted || got.CleanupStatus != domain.CleanupNotRequired {
		t.Fatalf("abandoned run: %s %s %v", got.Status, got.CleanupStatus, err)
	}
	if why, err := r.PendingRecovery(ctx, target.ID); err != nil || why != "" {
		t.Fatalf("reservation still held: %q %v", why, err)
	}
}
