package score

import (
	"fmt"
	"math"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// Comparison levels (design D8 revision 3). A scenario comparison is
// automatic and works for any saved or custom run; a qualification
// comparison is CompareCompatible, whose rules are unchanged.
const (
	LevelScenario      = "scenario"
	LevelQualification = "qualification"
)

// ZeroBaselineTolerance is the absolute tolerance, in the metric's own unit,
// for a metric whose baseline is zero (a percentage is undefined there).
// shortcut: one fixed value for every metric; make it per metric when a scenario needs it.
const ZeroBaselineTolerance = 1.0

// BaselineRun is the stored evidence of one finished campaign that baseline
// selection and scenario comparison read.
type BaselineRun struct {
	ID, ReleaseLabel, ScenarioVersionHash, TargetID string
	Status                                          domain.CampaignStatus
	Cleanup                                         domain.CleanupStatus
	EndedAt                                         time.Time
	Card                                            Scorecard
	HasCard                                         bool
}

// MetricDelta is one tracked metric against the baseline. Missing means the
// run did not produce a metric the baseline has: reported, never passed.
type MetricDelta struct {
	Name         string  `json:"name"`
	Unit         string  `json:"unit,omitempty"`
	Value        float64 `json:"value"`
	Ref          float64 `json:"ref"`
	WorsePct     float64 `json:"worsePct,omitempty"`
	AbsTolerance bool    `json:"absoluteTolerance,omitempty"`
	Missing      bool    `json:"missing,omitempty"`
	Regressed    bool    `json:"regressed,omitempty"`
}

// BaselineReport is saved with a run. NoBaseline is shown as "no baseline"
// and is not a failure.
type BaselineReport struct {
	Level      string        `json:"level"`
	BaselineID string        `json:"baselineId,omitempty"`
	NoBaseline bool          `json:"noBaseline,omitempty"`
	Pinned     bool          `json:"pinned,omitempty"`
	Regression bool          `json:"regression,omitempty"`
	Deltas     []MetricDelta `json:"deltas,omitempty"`
}

// ScenarioEligible reports why base cannot be run's scenario baseline, or nil.
func ScenarioEligible(run, base BaselineRun) error {
	switch {
	case base.ID == "" || base.ID == run.ID:
		return fmt.Errorf("baseline must be a different run")
	case run.ScenarioVersionHash == "" || base.ScenarioVersionHash != run.ScenarioVersionHash:
		return fmt.Errorf("baseline %s ran a different scenario version", base.ID)
	case run.TargetID == "" || base.TargetID != run.TargetID:
		return fmt.Errorf("baseline %s ran against a different target", base.ID)
	case !run.HasCard || !base.HasCard:
		return fmt.Errorf("baseline %s or the run has no stored scorecard", base.ID)
	case base.Card.ObserverConfig != run.Card.ObserverConfig:
		return fmt.Errorf("baseline %s has a different observer configuration", base.ID)
	case base.Status != domain.CampaignCompleted || base.Card.Verdict != domain.VerdictPass:
		return fmt.Errorf("baseline %s did not end PASS", base.ID)
	case base.Cleanup != domain.CleanupClean:
		return fmt.Errorf("baseline %s cleanup is not CLEAN", base.ID)
	case base.Card.EvidenceIncomplete:
		return fmt.Errorf("baseline %s has incomplete evidence", base.ID)
	}
	ref := make(map[string]Headline, len(base.Card.Headlines))
	for _, h := range base.Card.Headlines {
		ref[h.Name] = h
	}
	for _, h := range run.Card.Headlines {
		r, ok := ref[h.Name]
		switch {
		case !ok || math.IsNaN(r.Value) || math.IsInf(r.Value, 0):
			return fmt.Errorf("baseline %s has no evidence for metric %s", base.ID, h.Name)
		case r.Unit != h.Unit || r.HigherBetter != h.HigherBetter:
			return fmt.Errorf("baseline %s defines metric %s differently", base.ID, h.Name)
		}
	}
	return nil
}

// SelectScenarioBaseline returns the newest eligible run on the highest
// release below run's own; ok is false when there is none.
func SelectScenarioBaseline(run BaselineRun, history []BaselineRun) (BaselineRun, bool) {
	own, err := domain.ParseRelease(run.ReleaseLabel)
	if err != nil {
		return BaselineRun{}, false
	}
	var best BaselineRun
	var bestRel domain.Release
	found := false
	for _, h := range history {
		rel, err := domain.ParseRelease(h.ReleaseLabel)
		if err != nil || rel.Compare(own) >= 0 || ScenarioEligible(run, h) != nil {
			continue
		}
		if !found || rel.Compare(bestRel) > 0 || rel.Compare(bestRel) == 0 && h.EndedAt.After(best.EndedAt) {
			best, bestRel, found = h, rel, true
		}
	}
	return best, found
}

// CompareScenario compares the metrics the run produces with the baseline.
// A zero baseline uses ZeroBaselineTolerance; a baseline metric the run
// lacks is reported missing and marks a regression.
func CompareScenario(run, base Scorecard) ([]MetricDelta, bool) {
	pct := run.RegressionPct
	if pct == 0 {
		pct = 20
	}
	got := make(map[string]Headline, len(run.Headlines))
	for _, h := range run.Headlines {
		got[h.Name] = h
	}
	var out []MetricDelta
	regression := false
	for _, r := range base.Headlines {
		h, ok := got[r.Name]
		d := MetricDelta{Name: r.Name, Unit: r.Unit, Ref: r.Value}
		if !ok || math.IsNaN(h.Value) || math.IsInf(h.Value, 0) {
			d.Missing, d.Regressed = true, true
		} else {
			d.Value = h.Value
			worse := h.Value - r.Value
			if r.HigherBetter {
				worse = r.Value - h.Value
			}
			if r.Value == 0 {
				d.AbsTolerance, d.Regressed = true, worse > ZeroBaselineTolerance
			} else {
				d.WorsePct = worse / math.Abs(r.Value) * 100
				d.Regressed = worse*100 > math.Abs(r.Value)*pct
			}
		}
		regression = regression || d.Regressed
		out = append(out, d)
	}
	return out, regression
}
