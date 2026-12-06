package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

// dashData seeds finished runs; scenario tags come from the recorded scenario.
type dashData struct {
	pageData2
	suiteRuns []domain.CampaignSuiteRun
}

func (f *dashData) CampaignStatus(_ context.Context, id string) (appruntime.CampaignView, error) {
	c := f.campaigns[id]
	s := campaignscenario.Scenario{ID: c.ScenarioID, Tags: map[string][]string{"delivery": {"delivery"}, "tickets": {"tickets", "delivery"}}[c.ScenarioID]}
	return appruntime.CampaignView{Campaign: c, Scenario: &s}, nil
}
func (f *dashData) ListCampaigns(context.Context, domain.CampaignFilter) ([]domain.Campaign, error) {
	var out []domain.Campaign
	for _, c := range f.campaigns {
		out = append(out, c)
	}
	return out, nil
}
func (f *dashData) CampaignSuiteRuns(context.Context, string) ([]domain.CampaignSuiteRun, error) {
	return f.suiteRuns, nil
}

func seededDash() *dashData {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	card := func(v domain.Verdict, p95 float64, reasons ...string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"Verdict": v, "Reasons": reasons,
			"Headlines": []map[string]any{{"Name": "ticket_p95", "Value": p95, "Unit": "s"}},
			"Monitors":  map[string]any{"verdict": "PASS", "summary": map[string]any{"cpu_pct": map[string]any{"notifier": map[string]any{"peak": 71.5}}}}})
		return b
	}
	run := func(id, sc, rel, target, trig, by string, v domain.Verdict, day int, p95 float64, reasons ...string) domain.Campaign {
		return domain.Campaign{ID: id, ScenarioID: sc, ScenarioHash: "h-" + sc, ReleaseLabel: rel, TargetID: target, Trigger: trig, RunBy: by,
			Status: domain.CampaignCompleted, Verdict: v, StartedAt: t0.AddDate(0, 0, day), EndedAt: t0.AddDate(0, 0, day).Add(90 * time.Second),
			Scorecard: card(v, p95, reasons...)}
	}
	cs := []domain.Campaign{
		run("r1", "tickets", "26.4.6", "oscar", "cli", "agent", domain.VerdictPass, 0, 2.0),
		run("r2", "tickets", "26.4.7", "oscar", "cli", "agent", domain.VerdictFail, 1, 3.5, "tickets: 3 of 40 tickets missing"),
		run("r3", "delivery", "26.4.7", "oscar01", "ui", "human", domain.VerdictFail, 2, 1.0, "tickets: 5 of 40 tickets missing"),
		run("r4", "delivery", "26.4.7", "oscar", "api", "human", domain.VerdictPass, 3, 1.0),
	}
	cs[1].Baseline = json.RawMessage(`{"level":"scenario","baselineId":"r1","regression":true,"deltas":[{"name":"ticket_p95","unit":"s","value":3.5,"ref":2,"worsePct":75,"regressed":true}]}`)
	f := &dashData{pageData2: pageData2{campaigns: map[string]domain.Campaign{}}}
	for _, c := range cs {
		f.campaigns[c.ID] = c
	}
	f.suiteRuns = []domain.CampaignSuiteRun{{ID: "s1", Suite: "Release gate", ReleaseLabel: "26.4.7", TargetID: "oscar", Status: "COMPLETED", Verdict: domain.VerdictFail,
		Members: []domain.FrozenSuiteMember{{Scenario: "tickets@v1", CampaignID: "r2", Verdict: domain.VerdictFail}}, StartedAt: t0, EndedAt: t0.Add(time.Hour),
		Comparison: json.RawMessage(`{"previousSuiteRunId":"s0","regression":true,"members":[{"scenario":"tickets@v1","campaignId":"r2","previousCampaignId":"r1","verdict":"FAIL","previousVerdict":"PASS","regression":true,"deltas":[{"name":"ticket_p95","unit":"s","value":3.5,"ref":2,"worsePct":75,"regressed":true}]}]}`)}}
	return f
}

func getDash(t *testing.T, h http.Handler, q string) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/campaigns/dashboard"+q, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status=%d %s", q, w.Code, w.Body)
	}
	return w.Body.String()
}

func dashAPI(t *testing.T, h http.Handler, q string) runsDashboard {
	t.Helper()
	w := apiDo(h, http.MethodGet, "/api/v1/campaign/dashboard"+q, "", true, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("API %s status=%d %s", q, w.Code, w.Body)
	}
	var d struct{ Data runsDashboard }
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	return d.Data
}

// AC-1: a release lists each suite and scenario result next to its baseline.
func TestDashboardReleaseShowsBaselineDeltas(t *testing.T) {
	h := NewHandlerWithData(version.Info{Version: "test"}, seededDash())
	d := dashAPI(t, h, "?release=26.4.7")
	if len(d.Release) != 3 || len(d.Suites) != 1 || d.Suites[0].Suite != "Release gate" {
		t.Fatalf("release rows=%+v suites=%+v", d.Release, d.Suites)
	}
	var r2 *dashRun
	for i := range d.Release {
		if d.Release[i].ID == "r2" {
			r2 = &d.Release[i]
		}
	}
	if r2 == nil || r2.Baseline == nil || r2.Baseline.BaselineID != "r1" || !r2.Baseline.Deltas[0].Regressed {
		t.Fatalf("r2 baseline: %+v", r2)
	}
	if c := d.Suites[0].Comparison; c == nil || c.PreviousSuiteRunID != "s0" || !c.Regression || !c.Members[0].Deltas[0].Regressed {
		t.Fatalf("suite comparison: %+v", c)
	}
	body := getDash(t, h, "?release=26.4.7")
	for _, want := range []string{"Release gate", "ticket_p95", "75.0%", "r1", "no baseline", "s0", "suite regression"} {
		if !strings.Contains(body, want) {
			t.Errorf("release page lacks %q", want)
		}
	}
}

// AC-2: a scenario or suite shows its trend of verdict, duration and metrics.
func TestDashboardScenarioTrend(t *testing.T) {
	h := NewHandlerWithData(version.Info{Version: "test"}, seededDash())
	d := dashAPI(t, h, "?scenario=tickets")
	if len(d.Trend) != 2 || d.Trend[0].ID != "r1" || d.Trend[1].Verdict != domain.VerdictFail || d.Trend[1].DurationSeconds != 90 {
		t.Fatalf("trend: %+v", d.Trend)
	}
	if d.Trend[1].Metrics["ticket_p95"] != 3.5 || d.Trend[1].Metrics["cpu_pct notifier peak"] != 71.5 {
		t.Fatalf("metrics: %+v", d.Trend[1].Metrics)
	}
	if s := dashAPI(t, h, "?suite=Release+gate"); len(s.SuiteTrend) != 1 || s.SuiteTrend[0].DurationSeconds != 3600 {
		t.Fatalf("suite trend: %+v", s.SuiteTrend)
	}
	if body := getDash(t, h, "?scenario=tickets"); !strings.Contains(body, "cpu_pct notifier peak") || !strings.Contains(body, "90s") {
		t.Fatalf("trend page: %s", body)
	}
}

// AC-3, AC-4: pass rate per feature area and the most-failing checks.
func TestDashboardAreasAndFailures(t *testing.T) {
	h := NewHandlerWithData(version.Info{Version: "test"}, seededDash())
	d := dashAPI(t, h, "")
	areas := map[string]dashArea{}
	for _, a := range d.Areas {
		areas[a.Area] = a
	}
	if areas["delivery"].Runs != 4 || areas["delivery"].Passed != 2 || areas["tickets"].Runs != 2 || areas["tickets"].Passed != 1 {
		t.Fatalf("areas: %+v", d.Areas)
	}
	if len(d.Failures) != 1 || d.Failures[0].Check != "tickets: # of # tickets missing" || d.Failures[0].Count != 2 ||
		strings.Join(d.Failures[0].Targets, ",") != "oscar,oscar01" {
		t.Fatalf("failures: %+v", d.Failures)
	}
	body := getDash(t, h, "")
	if !strings.Contains(body, "tickets: # of # tickets missing") || !strings.Contains(body, "50%") {
		t.Fatalf("overview page: %s", body)
	}
}

// AC-5: target, trigger and run-by filter every view separately.
func TestDashboardFilters(t *testing.T) {
	h := NewHandlerWithData(version.Info{Version: "test"}, seededDash())
	if d := dashAPI(t, h, "?release=26.4.7&target=oscar"); len(d.Release) != 2 || len(d.Suites) != 1 {
		t.Fatalf("target filter: %+v", d.Release)
	}
	if d := dashAPI(t, h, "?trigger=ui"); len(d.Failures) != 1 || d.Failures[0].Count != 1 || len(d.Areas) != 1 {
		t.Fatalf("trigger filter: %+v %+v", d.Failures, d.Areas)
	}
	if d := dashAPI(t, h, "?run_by=human&scenario=tickets"); len(d.Trend) != 0 {
		t.Fatalf("run-by filter: %+v", d.Trend)
	}
	if d := dashAPI(t, h, "?run_by=agent&trigger=cli&release=26.4.7"); len(d.Release) != 1 || d.Release[0].ID != "r2" {
		t.Fatalf("combined filters: %+v", d.Release)
	}
	if d := dashAPI(t, h, "?release=26.4.7&trigger=ui"); len(d.Suites) != 0 {
		t.Fatalf("trigger filter on suites: %+v", d.Suites)
	}
	if d := dashAPI(t, h, "?release=26.4.7&trigger=cli&run_by=agent"); len(d.Suites) != 1 {
		t.Fatalf("matching suite filter: %+v", d.Suites)
	}
	if d := dashAPI(t, h, "?suite=Release+gate&run_by=human"); len(d.SuiteTrend) != 0 {
		t.Fatalf("run-by filter on suite trend: %+v", d.SuiteTrend)
	}
	if d := dashAPI(t, h, "?trigger=api"); len(d.Failures) != 0 || len(d.Areas) != 1 || d.Areas[0].Passed != 1 {
		t.Fatalf("api trigger: %+v", d)
	}
}
