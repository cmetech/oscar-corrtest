package score

import (
	"strings"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

func baselineRun(id, release string, ended int) BaselineRun {
	return BaselineRun{ID: id, ReleaseLabel: release, ScenarioVersionHash: "h1", TargetID: "t1",
		Status: domain.CampaignCompleted, Cleanup: domain.CleanupClean, EndedAt: time.Unix(int64(ended), 0), HasCard: true,
		Card: Scorecard{Verdict: domain.VerdictPass, ObserverConfig: "obs", Headlines: []Headline{{Name: "p95", Value: 100, Unit: "ms"}}}}
}

// AC-5: newest eligible run on the highest release below the run's own.
func TestSelectScenarioBaselinePicksHighestLowerReleaseNewestRun(t *testing.T) {
	run := baselineRun("run", "26.4.7", 100)
	history := []BaselineRun{
		baselineRun("old-release", "26.4.6", 90),
		baselineRun("rc2-older", "26.4.7-rc10", 10),
		baselineRun("rc2-newer", "26.4.7-rc10", 20),
		baselineRun("rc9", "26.4.7-rc9", 95),
		baselineRun("same", "26.4.7", 50),
		baselineRun("higher", "26.4.8", 60),
		baselineRun("unlabelled", "", 99),
	}
	got, ok := SelectScenarioBaseline(run, history)
	if !ok || got.ID != "rc2-newer" {
		t.Fatalf("baseline = %q, %v; want rc2-newer", got.ID, ok)
	}
}

// AC-5: every compatibility key and outcome check excludes a run; none left is "no baseline".
func TestSelectScenarioBaselineRejectsIneligibleRuns(t *testing.T) {
	run := baselineRun("run", "26.4.7", 100)
	mutate := map[string]func(*BaselineRun){
		"version":  func(b *BaselineRun) { b.ScenarioVersionHash = "h2" },
		"target":   func(b *BaselineRun) { b.TargetID = "t2" },
		"observer": func(b *BaselineRun) { b.Card.ObserverConfig = "other" },
		"verdict":  func(b *BaselineRun) { b.Card.Verdict = domain.VerdictFail },
		"status":   func(b *BaselineRun) { b.Status = domain.CampaignInterrupted },
		"cleanup":  func(b *BaselineRun) { b.Cleanup = domain.CleanupDirty },
		"evidence": func(b *BaselineRun) { b.Card.EvidenceIncomplete = true },
		"unit":     func(b *BaselineRun) { b.Card.Headlines[0].Unit = "s" },
		"metric":   func(b *BaselineRun) { b.Card.Headlines[0].Name = "p99" },
	}
	for name, m := range mutate {
		b := baselineRun("b", "26.4.6", 1)
		m(&b)
		if _, ok := SelectScenarioBaseline(run, []BaselineRun{b}); ok {
			t.Errorf("%s: ineligible baseline selected", name)
		}
		if err := ScenarioEligible(run, b); err == nil {
			t.Errorf("%s: pin accepted", name)
		}
	}
	if _, ok := SelectScenarioBaseline(BaselineRun{ID: "x", ReleaseLabel: "bad"}, []BaselineRun{baselineRun("b", "26.4.6", 1)}); ok {
		t.Error("unlabelled run got a baseline")
	}
}

// AC-7: tolerance, zero baseline absolute tolerance, missing metric reported.
func TestCompareScenarioTolerances(t *testing.T) {
	base := Scorecard{Headlines: []Headline{
		{Name: "p95", Value: 100, Unit: "ms"},
		{Name: "rate", Value: 10, Unit: "/s", HigherBetter: true},
		{Name: "lost", Value: 0, Unit: "alerts"},
		{Name: "gone", Value: 5, Unit: "x"},
	}}
	run := Scorecard{Headlines: []Headline{
		{Name: "p95", Value: 120, Unit: "ms"},                    // exactly 20%: not regressed
		{Name: "rate", Value: 7, Unit: "/s", HigherBetter: true}, // 30% worse
		{Name: "lost", Value: 2, Unit: "alerts"},                 // zero baseline, +2 > 1
	}}
	deltas, regression := CompareScenario(run, base)
	want := map[string][2]bool{"p95": {false, false}, "rate": {true, false}, "lost": {true, false}, "gone": {true, true}}
	if !regression || len(deltas) != 4 {
		t.Fatalf("regression=%v deltas=%+v", regression, deltas)
	}
	var names []string
	for _, d := range deltas {
		names = append(names, d.Name)
		if w := want[d.Name]; d.Regressed != w[0] || d.Missing != w[1] {
			t.Errorf("%s: regressed=%v missing=%v, want %v", d.Name, d.Regressed, d.Missing, w)
		}
		if d.Name == "lost" && !d.AbsTolerance {
			t.Error("zero baseline must use the absolute tolerance")
		}
	}
	run.Headlines[2].Value = 1
	run.Headlines = append(run.Headlines, Headline{Name: "gone", Value: 5, Unit: "x"})
	run.Headlines[1].Value = 10
	if _, regression := CompareScenario(run, base); regression {
		t.Errorf("within tolerance marked regression (%s)", strings.Join(names, ","))
	}
}
