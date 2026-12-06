package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// targetedEngine is a fakeEngine bound to one target.
type targetedEngine struct {
	*fakeEngine
	target string
}

func (e targetedEngine) CampaignTargetID() string { return e.target }

// SharesTargets stands in for the step executor (OSC-492).
func (targetedEngine) SharesTargets() {}

// laneOnlyEngine is the lane engine of today: bound to a target, no step executor.
type laneOnlyEngine struct {
	*fakeEngine
	target string
}

func (e laneOnlyEngine) CampaignTargetID() string { return e.target }

// TestLaneEngineRunsStepOnlyExclusive: the lane engine runs prechecks and lane
// preparation for every scenario, so an owned step-only run takes the target
// alone until a step executor runs it.
func TestLaneEngineRunsStepOnlyExclusive(t *testing.T) {
	e := laneOnlyEngine{fakeEngine: newFakeEngine(), target: "t_lane"}
	r := openCampaignRuntime(t, t.TempDir(), e)
	defer func() { close(e.release); _ = r.Close() }()
	if _, err := startStep(r, stepScenario("a", ownedStep)); err != nil {
		t.Fatal(err)
	}
	<-e.started
	if _, err := startStep(r, stepScenario("b", ownedStep)); !errors.Is(err, ErrCampaignActive) {
		t.Fatalf("second step-only run on the lane engine: %v", err)
	}
}

func sharedTargetRuntime(t *testing.T, disposable bool) (*Runtime, targetedEngine) {
	t.Helper()
	e := targetedEngine{fakeEngine: newFakeEngine(), target: "t_shared"}
	e.started = make(chan string, 8)
	r := openCampaignRuntime(t, t.TempDir(), e)
	t.Cleanup(func() { close(e.release); _ = r.Close() })
	now := time.Now().UTC()
	if err := r.database.CreateTarget(context.Background(), domain.Target{ID: e.target, DisplayName: "lab", BaseURL: "https://oscar.example", APIProfile: "public-v1",
		Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "K"}, Disposable: disposable, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return r, e
}

func stepScenario(id string, steps ...campaignscenario.Step) campaignscenario.Scenario {
	f := campaignscenario.File{ID: id, Version: "1", Custom: true, Setup: steps}
	s := f.Scenario()
	e := campaignscenario.ClassifyEffects(f)
	s.Effects = &e
	return s
}

var (
	ownedStep  = campaignscenario.Step{Name: "rule", Type: "create-rule", Effect: campaignscenario.EffectOwned}
	globalStep = campaignscenario.Step{Name: "policy", Type: "set-resend-policy", Effect: campaignscenario.EffectGlobal}
)

func startStep(r *Runtime, s campaignscenario.Scenario) (domain.Campaign, error) {
	return r.StartCampaign(context.Background(), CampaignOptions{Scenario: s, Trigger: "cli", RunBy: "agent"})
}

// TestOwnedStepRunsShareATarget is OSC-494 AC-2 and AC-3: two owned step-only
// runs run at once with their own prefix and labels, and a lane campaign is
// refused beside them, naming the holders.
func TestOwnedStepRunsShareATarget(t *testing.T) {
	r, e := sharedTargetRuntime(t, false)
	a, err := startStep(r, stepScenario("a", ownedStep))
	if err != nil {
		t.Fatal(err)
	}
	b, err := startStep(r, stepScenario("b", ownedStep))
	if err != nil {
		t.Fatalf("second shared run: %v", err)
	}
	<-e.started
	<-e.started
	held, err := r.database.TargetReservations(context.Background(), e.target)
	if err != nil || len(held) != 2 || held[0].Kind != "shared" || held[1].Kind != "shared" {
		t.Fatalf("reservations %+v err=%v", held, err)
	}
	for _, c := range []domain.Campaign{a, b} {
		view, err := r.CampaignStatus(context.Background(), c.ID)
		if err != nil || view.Options == nil || !view.Options.Shared || view.Options.NamePrefix != campaignNamePrefix(c.ID) || view.Options.Labels["corrtest_run"] != c.ID {
			t.Fatalf("%s options %+v err=%v", c.ID, view.Options, err)
		}
		if view.Campaign.TargetID != e.target {
			t.Fatalf("%s stored target %q", c.ID, view.Campaign.TargetID)
		}
	}
	if campaignNamePrefix(a.ID) == campaignNamePrefix(b.ID) {
		t.Fatal("shared runs share a prefix")
	}
	if _, err := r.StartCampaign(context.Background(), CampaignOptions{Scenario: campaignscenario.AlertingDayV1(), Trigger: "cli", RunBy: "human"}); !errors.Is(err, ErrCampaignActive) {
		t.Fatalf("lane campaign beside shared runs: %v", err)
	}
}

// TestLaneCampaignIsExclusiveAndAdmitted is Corey's 2026-12-06 decision and
// AC-3: on a non-disposable target a lane campaign is admitted, takes the
// target alone, and a step-only run beside it is refused with the reason.
func TestLaneCampaignIsExclusiveAndAdmitted(t *testing.T) {
	r, e := sharedTargetRuntime(t, false)
	c, err := r.StartCampaign(context.Background(), CampaignOptions{Scenario: campaignscenario.AlertingDayV1(), Trigger: "cli", RunBy: "human"})
	if err != nil {
		t.Fatalf("lane campaign on non-disposable target: %v", err)
	}
	<-e.started
	held, _ := r.database.TargetReservations(context.Background(), e.target)
	if len(held) != 1 || held[0].Kind != "campaign" || held[0].OwnerID != c.ID {
		t.Fatalf("reservations %+v", held)
	}
	if _, err := startStep(r, stepScenario("a", ownedStep)); !errors.Is(err, ErrCampaignActive) {
		t.Fatalf("shared run beside lanes: %v", err)
	}
}

// TestGlobalStepNeedsDisposableTarget is AC-4 and AC-5: a global step (or an
// unscoped api-call) is refused on a non-disposable target before any write;
// on a disposable target it runs, alone.
func TestGlobalStepNeedsDisposableTarget(t *testing.T) {
	t.Run("non-disposable refuses with zero writes", func(t *testing.T) {
		r, e := sharedTargetRuntime(t, false)
		for _, st := range []campaignscenario.Step{globalStep, {Name: "raw", Type: "api-call"}} {
			if _, err := startStep(r, stepScenario("g", st)); !errors.Is(err, campaignscenario.ErrGlobalOnSharedTarget) {
				t.Fatalf("%s: %v", st.Name, err)
			}
		}
		list, _ := r.ListCampaigns(context.Background(), domain.CampaignFilter{})
		held, _ := r.database.TargetReservations(context.Background(), e.target)
		if len(list) != 0 || len(held) != 0 || r.campaignActive.Load() {
			t.Fatalf("refusal wrote: campaigns=%d reservations=%d", len(list), len(held))
		}
	})
	t.Run("disposable runs one at a time", func(t *testing.T) {
		r, e := sharedTargetRuntime(t, true)
		if _, err := startStep(r, stepScenario("g", globalStep)); err != nil {
			t.Fatal(err)
		}
		<-e.started
		if _, err := startStep(r, stepScenario("o", ownedStep)); !errors.Is(err, ErrCampaignActive) {
			t.Fatalf("owned run beside a global one: %v", err)
		}
	})
}
