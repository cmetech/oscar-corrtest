package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"time"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
)

// Runs dashboard (OSC-498): release, scenario/suite trend, feature-area pass
// rate and most-failing checks, all read from the ledger's finished runs.

type dashFilter struct {
	Target, Trigger, RunBy, Release, Scenario, Suite string
}

type dashRun struct {
	ID              string                `json:"id"`
	Scenario        string                `json:"scenario"`
	Release         string                `json:"release"`
	Target          string                `json:"target"`
	Trigger         string                `json:"trigger"`
	RunBy           string                `json:"runBy"`
	Verdict         domain.Verdict        `json:"verdict"`
	StartedAt       time.Time             `json:"startedAt"`
	DurationSeconds float64               `json:"durationSeconds"`
	Metrics         map[string]float64    `json:"metrics,omitempty"`
	Baseline        *score.BaselineReport `json:"baseline,omitempty"`
}

type dashSuiteRun struct {
	ID              string                      `json:"id"`
	Suite           string                      `json:"suite"`
	Release         string                      `json:"release"`
	Target          string                      `json:"target"`
	Verdict         domain.Verdict              `json:"verdict"`
	StartedAt       time.Time                   `json:"startedAt"`
	DurationSeconds float64                     `json:"durationSeconds"`
	Members         []domain.FrozenSuiteMember  `json:"members"`
	Comparison      *appruntime.SuiteComparison `json:"comparison,omitempty"`
}

type dashArea struct {
	Area   string `json:"area"`
	Runs   int    `json:"runs"`
	Passed int    `json:"passed"`
	// PassPct is Passed/Runs as a whole percentage.
	PassPct int `json:"passPct"`
}

type dashFailure struct {
	Check   string   `json:"check"`
	Count   int      `json:"count"`
	Targets []string `json:"targets"`
}

type runsDashboard struct {
	Filter     dashFilter     `json:"filter"`
	Releases   []string       `json:"releases"`
	Scenarios  []string       `json:"scenarios"`
	Release    []dashRun      `json:"release,omitempty"`
	Suites     []dashSuiteRun `json:"suites,omitempty"`
	Trend      []dashRun      `json:"trend,omitempty"`
	SuiteTrend []dashSuiteRun `json:"suiteTrend,omitempty"`
	Areas      []dashArea     `json:"areas"`
	Failures   []dashFailure  `json:"failures"`
}

type suiteRunLister interface {
	CampaignSuiteRuns(context.Context, string) ([]domain.CampaignSuiteRun, error)
}

func dashFilterFrom(r *http.Request) dashFilter {
	q := r.URL.Query()
	return dashFilter{Target: q.Get("target"), Trigger: q.Get("trigger"), RunBy: q.Get("run_by"),
		Release: q.Get("release"), Scenario: q.Get("scenario"), Suite: q.Get("suite")}
}

func (f dashFilter) keep(c domain.Campaign) bool {
	return (f.Target == "" || c.TargetID == f.Target) && (f.Trigger == "" || c.Trigger == f.Trigger) && (f.RunBy == "" || c.RunBy == f.RunBy)
}

var digits = regexp.MustCompile(`[0-9]+(\.[0-9]+)?`)

// checkKey groups a scorecard reason across runs: its numbers vary per run.
func checkKey(reason string) string { return digits.ReplaceAllString(reason, "#") }

func duration(start, end time.Time) float64 {
	if end.IsZero() {
		return 0
	}
	return end.Sub(start).Seconds()
}

func toDashRun(c domain.Campaign) dashRun {
	d := dashRun{ID: c.ID, Scenario: c.ScenarioID, Release: c.ReleaseLabel, Target: c.TargetID, Trigger: c.Trigger, RunBy: c.RunBy,
		Verdict: c.Verdict, StartedAt: c.StartedAt, DurationSeconds: duration(c.StartedAt, c.EndedAt)}
	var rep score.BaselineReport
	if len(c.Baseline) > 0 && json.Unmarshal(c.Baseline, &rep) == nil {
		d.Baseline = &rep
	}
	if card, ok := parseCard(c); ok {
		d.Metrics = map[string]float64{}
		for _, h := range card.Headlines {
			d.Metrics[h.Name] = h.Value
		}
		if card.Monitors != nil { // OSC-484 per-service summaries
			for metric, svcs := range card.Monitors.Summary {
				for svc, st := range svcs {
					d.Metrics[metric+" "+svc+" peak"] = st.Peak
				}
			}
		}
	}
	return d
}

func toDashSuite(s domain.CampaignSuiteRun) dashSuiteRun {
	d := dashSuiteRun{ID: s.ID, Suite: s.Suite, Release: s.ReleaseLabel, Target: s.TargetID, Verdict: s.Verdict,
		StartedAt: s.StartedAt, DurationSeconds: duration(s.StartedAt, s.EndedAt), Members: s.Members}
	var cmp appruntime.SuiteComparison
	if len(s.Comparison) > 0 && json.Unmarshal(s.Comparison, &cmp) == nil {
		d.Comparison = &cmp
	}
	return d
}

// keepSuite applies the target filter, and trigger/run-by through the member
// campaigns: a suite run records neither, so every launched member must match.
func (f dashFilter) keepSuite(s domain.CampaignSuiteRun, byID map[string]domain.Campaign) bool {
	if f.Target != "" && s.TargetID != f.Target {
		return false
	}
	if f.Trigger == "" && f.RunBy == "" {
		return true
	}
	seen := false
	for _, m := range s.Members {
		c, ok := byID[m.CampaignID]
		if !ok {
			continue
		}
		if !f.keep(c) {
			return false
		}
		seen = true
	}
	return seen
}

// buildDashboard aggregates finished runs; tags resolves a run's feature areas.
func buildDashboard(cs []domain.Campaign, suites []domain.CampaignSuiteRun, f dashFilter, tags func(domain.Campaign) []string) runsDashboard {
	d := runsDashboard{Filter: f, Areas: []dashArea{}, Failures: []dashFailure{}}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].StartedAt.Before(cs[j].StartedAt) })
	releases, scenarios := map[string]bool{}, map[string]bool{}
	areas := map[string]*dashArea{}
	fails := map[string]*dashFailure{}
	failTargets := map[string]map[string]bool{}
	for _, c := range cs {
		if !f.keep(c) || !campaignTerminal(c.Status) || c.Verdict == "" {
			continue
		}
		releases[c.ReleaseLabel], scenarios[c.ScenarioID] = true, true
		if f.Release != "" && c.ReleaseLabel == f.Release {
			d.Release = append(d.Release, toDashRun(c))
		}
		if f.Scenario != "" && c.ScenarioID == f.Scenario {
			d.Trend = append(d.Trend, toDashRun(c))
		}
		for _, t := range tags(c) {
			a := areas[t]
			if a == nil {
				a = &dashArea{Area: t}
				areas[t] = a
			}
			a.Runs++
			if c.Verdict == domain.VerdictPass {
				a.Passed++
			}
		}
		if card, ok := parseCard(c); ok && c.Verdict != domain.VerdictPass {
			for _, reason := range card.Reasons {
				k := checkKey(reason)
				if fails[k] == nil {
					fails[k], failTargets[k] = &dashFailure{Check: k}, map[string]bool{}
				}
				fails[k].Count++
				failTargets[k][c.TargetID] = true
			}
		}
	}
	byID := make(map[string]domain.Campaign, len(cs))
	for _, c := range cs {
		byID[c.ID] = c
	}
	for _, s := range suites {
		if !f.keepSuite(s, byID) {
			continue
		}
		if f.Release != "" && s.ReleaseLabel == f.Release {
			d.Suites = append(d.Suites, toDashSuite(s))
		}
		if f.Suite != "" && s.Suite == f.Suite {
			d.SuiteTrend = append(d.SuiteTrend, toDashSuite(s))
		}
	}
	sort.SliceStable(d.SuiteTrend, func(i, j int) bool { return d.SuiteTrend[i].StartedAt.Before(d.SuiteTrend[j].StartedAt) })
	d.Releases, d.Scenarios = sortedKeys(releases), sortedKeys(scenarios)
	for _, a := range areas {
		a.PassPct = a.Passed * 100 / a.Runs
		d.Areas = append(d.Areas, *a)
	}
	sort.Slice(d.Areas, func(i, j int) bool { return d.Areas[i].Area < d.Areas[j].Area })
	for k, x := range fails {
		x.Targets = sortedKeys(failTargets[k])
		d.Failures = append(d.Failures, *x)
	}
	sort.Slice(d.Failures, func(i, j int) bool {
		a, b := d.Failures[i], d.Failures[j]
		return a.Count > b.Count || a.Count == b.Count && a.Check < b.Check
	})
	if len(d.Failures) > 20 {
		d.Failures = d.Failures[:20]
	}
	return d
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// loadDashboard reads every run and resolves tags once per scenario hash.
// shortcut: reads the whole ledger per request; page it when runs reach thousands.
func loadDashboard(ctx context.Context, ctl campaignController, data DataSource, f dashFilter) (runsDashboard, error) {
	cs, err := ctl.ListCampaigns(ctx, domain.CampaignFilter{})
	if err != nil {
		return runsDashboard{}, err
	}
	var suites []domain.CampaignSuiteRun
	if sl, ok := data.(suiteRunLister); ok {
		if suites, err = sl.CampaignSuiteRuns(ctx, ""); err != nil {
			return runsDashboard{}, err
		}
	}
	cache := map[string][]string{}
	tags := func(c domain.Campaign) []string {
		if t, ok := cache[c.ScenarioHash]; ok {
			return t
		}
		var t []string
		if s, ok := campaignscenario.ByHash(c.ScenarioHash); ok {
			t = s.Tags
		} else if v, err := ctl.CampaignStatus(ctx, c.ID); err == nil && v.Scenario != nil {
			t = v.Scenario.Tags
		}
		if len(t) == 0 {
			t = []string{"untagged"}
		}
		cache[c.ScenarioHash] = t
		return t
	}
	return buildDashboard(cs, suites, f, tags), nil
}
