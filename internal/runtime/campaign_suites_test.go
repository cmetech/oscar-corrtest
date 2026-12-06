package runtime

import (
	"context"

	"encoding/json"
	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// completingEngine finishes each campaign at once with the verdict set for
// its scenario and a one-headline scorecard.
type completingEngine struct {
	r        *Runtime
	verdicts map[string]domain.Verdict
	value    float64
	started  []string
}

func (e *completingEngine) CampaignTargetID() string { return "target-1" }

func (e *completingEngine) Run(ctx context.Context, id string, o CampaignOptions) error {
	e.started = append(e.started, o.Scenario.ID+"@"+o.Scenario.Version)
	v := e.verdicts[o.Scenario.ID]
	if v == "" {
		v = domain.VerdictPass
	}
	at := time.Now().UTC()
	for _, s := range []domain.CampaignStatus{domain.CampaignRunning, domain.CampaignDraining, domain.CampaignCleaningUp} {
		if err := e.r.database.TransitionCampaign(ctx, id, s, at, "test"); err != nil {
			return err
		}
	}
	card, _ := json.Marshal(score.Scorecard{Verdict: v, ObserverConfig: "obs", Headlines: []score.Headline{{Name: "p95", Value: e.value, Unit: "ms"}}})
	return e.r.database.CompleteCampaign(ctx, id, v, domain.CleanupClean, false, card, json.RawMessage(`{}`), at.Add(time.Millisecond))
}

func (e *completingEngine) Recover(context.Context, string) error { return nil }

func openSuiteRuntime(t *testing.T) (*Runtime, *completingEngine) {
	e := &completingEngine{verdicts: map[string]domain.Verdict{}, value: 100}
	r := openCampaignRuntime(t, t.TempDir(), e)
	e.r, r.suitePoll = r, time.Millisecond
	t.Cleanup(func() { _ = r.Close() })
	return r, e
}

func waitSuite(t *testing.T, r *Runtime, id string) domain.CampaignSuiteRun {
	t.Helper()
	for range 2000 {
		run, err := r.CampaignSuiteRun(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != "RUNNING" {
			return run
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("suite did not finish")
	return domain.CampaignSuiteRun{}
}

const smoke, retry = "alerting-day-smoke@v1", "delivery-retry@v1"

// AC-2, AC-3, AC-9: frozen members run in order with one verdict; a failing
// required member fails the suite; the next run compares with the previous one.
func TestSuiteRunsFrozenMembersInOrder(t *testing.T) {
	r, e := openSuiteRuntime(t)
	ctx := context.Background()
	if _, err := r.SaveCampaignSuite(ctx, domain.CampaignSuite{Name: "gate", Members: []domain.CampaignSuiteMember{{Scenario: smoke, Required: true}, {Scenario: retry}}}); err != nil {
		t.Fatal(err)
	}
	first, err := r.StartCampaignSuite(ctx, "gate", SuiteOptions{ReleaseLabel: "26.4.7-rc3", Trigger: "cli", RunBy: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	// A mid-suite edit changes nothing in the started run.
	if _, err := r.SaveCampaignSuite(ctx, domain.CampaignSuite{Name: "gate", Members: []domain.CampaignSuiteMember{{Scenario: retry, Required: true}}}); err != nil {
		t.Fatal(err)
	}
	done := waitSuite(t, r, first.ID)
	if done.Verdict != domain.VerdictPass || len(done.Members) != 2 || done.Members[0].Scenario != smoke || done.Members[0].ScenarioVersionHash == "" ||
		done.Members[0].CampaignID == "" || done.Members[1].Verdict != domain.VerdictPass {
		t.Fatalf("first suite run: %+v", done)
	}
	if len(e.started) != 2 || e.started[0] != smoke || e.started[1] != retry {
		t.Fatalf("member order: %v", e.started)
	}
	var cmp SuiteComparison
	if err := json.Unmarshal(done.Comparison, &cmp); err != nil || !cmp.NoBaseline {
		t.Fatalf("first run must have no previous suite run: %s", done.Comparison)
	}
	c, _ := r.database.GetCampaign(ctx, done.Members[0].CampaignID)
	if c.ReleaseLabel != "26.4.7-rc3" || c.TargetID != "target-1" {
		t.Fatalf("member campaign: %+v", c)
	}

	// Same frozen membership again (restore the suite), with a regression.
	if _, err := r.SaveCampaignSuite(ctx, domain.CampaignSuite{Name: "gate", Members: []domain.CampaignSuiteMember{{Scenario: smoke, Required: true}, {Scenario: retry}}}); err != nil {
		t.Fatal(err)
	}
	e.value = 200
	second, err := r.StartCampaignSuite(ctx, "gate", SuiteOptions{ReleaseLabel: "26.4.7-rc4", Trigger: "cli", RunBy: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	done = waitSuite(t, r, second.ID)
	if err := json.Unmarshal(done.Comparison, &cmp); err != nil || cmp.PreviousSuiteRunID != first.ID || !cmp.Regression || len(cmp.Members) != 2 {
		t.Fatalf("suite comparison: %s", done.Comparison)
	}

	// A failing required member fails the suite; an optional failure does not.
	e.verdicts["alerting-day-smoke"] = domain.VerdictFail
	third, _ := r.StartCampaignSuite(ctx, "gate", SuiteOptions{Trigger: "cli", RunBy: "agent"})
	if got := waitSuite(t, r, third.ID); got.Verdict != domain.VerdictFail {
		t.Fatalf("failing required member: %+v", got)
	}
}

// AC-3: SKIPPED, ERROR or never started on a required member fails the suite.
func TestSuiteVerdict(t *testing.T) {
	cases := map[string][]domain.FrozenSuiteMember{
		"never started": {{Required: true, Error: "refused"}},
		"skipped":       {{Required: true, Verdict: domain.Verdict("SKIPPED")}},
		"interrupted":   {{Required: true, Verdict: domain.Verdict(domain.CampaignInterrupted)}},
	}
	for name, m := range cases {
		if SuiteVerdict(m) != domain.VerdictFail {
			t.Errorf("%s must FAIL", name)
		}
	}
	if SuiteVerdict([]domain.FrozenSuiteMember{{Required: true, Verdict: domain.VerdictPass}, {Verdict: domain.VerdictFail}}) != domain.VerdictPass {
		t.Error("optional failure must not fail the suite")
	}
}

// AC-4: a bad release label refuses the run before anything starts.
func TestBadReleaseLabelRefusesStart(t *testing.T) {
	r, e := openSuiteRuntime(t)
	ctx := context.Background()
	if _, err := r.StartCampaign(ctx, CampaignOptions{Scenario: mustLookup(t, smoke), Trigger: "cli", RunBy: "agent", ReleaseLabel: "26.4.7rc3"}); err == nil {
		t.Fatal("bad label accepted")
	}
	_, _ = r.SaveCampaignSuite(ctx, domain.CampaignSuite{Name: "g", Members: []domain.CampaignSuiteMember{{Scenario: smoke, Required: true}}})
	if _, err := r.StartCampaignSuite(ctx, "g", SuiteOptions{ReleaseLabel: "latest"}); err == nil {
		t.Fatal("bad suite label accepted")
	}
	if len(e.started) != 0 {
		t.Fatal("a run started")
	}
}

// AC-5, AC-6, AC-8: baseline saved on finish (or no baseline), pin checks, label correction.
func TestBaselineSelectedWhenRunFinishes(t *testing.T) {
	r, e := openSuiteRuntime(t)
	ctx := context.Background()
	run := func(label string) domain.Campaign {
		c, err := r.StartCampaign(ctx, CampaignOptions{Scenario: mustLookup(t, smoke), Trigger: "cli", RunBy: "agent", ReleaseLabel: label})
		if err != nil {
			t.Fatal(err)
		}
		r.waitCampaign(ctx, c.ID)
		got, _ := r.database.GetCampaign(ctx, c.ID)
		return got
	}
	first := run("26.4.6")
	var rep score.BaselineReport
	if err := json.Unmarshal(first.Baseline, &rep); err != nil || !rep.NoBaseline || rep.Level != score.LevelScenario {
		t.Fatalf("first run: %s", first.Baseline)
	}
	e.value = 130
	second := run("26.4.7-rc1")
	if err := json.Unmarshal(second.Baseline, &rep); err != nil || rep.BaselineID != first.ID || !rep.Regression {
		t.Fatalf("second run baseline: %s", second.Baseline)
	}
	// AC-6: a failing run is rejected as a pin; an eligible one is accepted.
	e.verdicts["alerting-day-smoke"] = domain.VerdictFail
	failed := run("26.4.7-rc2")
	if _, err := r.PinScenarioBaseline(ctx, second.ID, failed.ID); err == nil {
		t.Fatal("failing baseline pinned")
	}
	if rep, err := r.PinScenarioBaseline(ctx, failed.ID, second.ID); err != nil || !rep.Pinned || rep.BaselineID != second.ID {
		t.Fatalf("pin: %+v %v", rep, err)
	}
	before, _ := r.database.GetCampaign(ctx, second.ID)
	if err := r.CorrectReleaseLabel(ctx, second.ID, "bad", "tester"); err == nil {
		t.Fatal("bad correction accepted")
	}
	if err := r.CorrectReleaseLabel(ctx, second.ID, "26.4.7-rc9", "tester"); err != nil {
		t.Fatal(err)
	}
	after, _ := r.database.GetCampaign(ctx, second.ID)
	if after.ReleaseLabel != "26.4.7-rc9" || string(after.Baseline) != string(before.Baseline) || string(after.Report) != string(before.Report) {
		t.Fatal("correction rewrote a produced report")
	}
}

func mustLookup(t *testing.T, ref string) campaignscenario.Scenario {
	t.Helper()
	s, ok := campaignscenario.Lookup(ref)
	if !ok {
		t.Fatalf("no built-in %s", ref)
	}
	return s
}
