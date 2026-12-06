package sqlite

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// AC-8: a release label correction is audited and leaves produced reports alone.
func TestReleaseLabelCorrectionIsAuditedAndKeepsReports(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	at := time.Now().UTC()
	c := domain.Campaign{ID: "camp_l", ScenarioID: "s", ScenarioHash: "h", ReleaseLabel: "26.4.7-rc3", TargetID: "t1", Trigger: "cli", RunBy: "agent", Status: domain.CampaignPrecheck, StartedAt: at}
	if err := d.CreateCampaign(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, s := range []domain.CampaignStatus{domain.CampaignRunning, domain.CampaignDraining, domain.CampaignCleaningUp} {
		if err := d.TransitionCampaign(ctx, c.ID, s, at, "x"); err != nil {
			t.Fatal(err)
		}
	}
	report := json.RawMessage(`{"r":1}`)
	if err := d.CompleteCampaign(ctx, c.ID, domain.VerdictPass, domain.CleanupClean, false, json.RawMessage(`{"s":1}`), report, at); err != nil {
		t.Fatal(err)
	}
	if err := d.SetCampaignBaseline(ctx, c.ID, json.RawMessage(`{"level":"scenario","noBaseline":true}`), at, "no baseline"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetCampaignReleaseLabel(ctx, c.ID, "26.4.7-rc4", "anonymous", at); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetCampaign(ctx, c.ID)
	if err != nil || got.ReleaseLabel != "26.4.7-rc4" || got.TargetID != "t1" || string(got.Report) != string(report) || string(got.Baseline) != `{"level":"scenario","noBaseline":true}` {
		t.Fatalf("after correction: %+v %v", got, err)
	}
	ev, ok, err := d.FirstCampaignEvent(ctx, c.ID, domain.CampaignReleaseLabelEvent)
	if err != nil || !ok || string(ev.Detail) != `{"by":"anonymous","from":"26.4.7-rc3","to":"26.4.7-rc4"}` {
		t.Fatalf("audit event: %+v %v %v", ev, ok, err)
	}
	if err := d.SetCampaignReleaseLabel(ctx, "camp_missing", "26.4.7", "x", at); err != ErrNotFound {
		t.Fatalf("missing campaign: %v", err)
	}
}

// AC-1 store: favorites star and unstar idempotently.
func TestCampaignFavorites(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	at := time.Now()
	for i, s := range []string{"b@v1", "a@v1", "b@v1"} {
		if err := d.SetCampaignFavorite(ctx, s, true, at.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.SetCampaignFavorite(ctx, "a@v1", false, at); err != nil {
		t.Fatal(err)
	}
	got, err := d.CampaignFavorites(ctx)
	if err != nil || len(got) != 1 || got[0] != "b@v1" {
		t.Fatalf("favorites = %v %v", got, err)
	}
}

// AC-2 store: a suite edit does not change a started suite run's frozen members.
func TestSuiteRunKeepsFrozenMembers(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	at := time.Now().UTC()
	s := domain.CampaignSuite{Name: "gate", Members: []domain.CampaignSuiteMember{{Scenario: "a@v1", Required: true}}, UpdatedAt: at}
	if err := d.SaveCampaignSuite(ctx, s); err != nil {
		t.Fatal(err)
	}
	run := domain.CampaignSuiteRun{ID: "suite_1", Suite: "gate", ReleaseLabel: "26.4.7", TargetID: "t", Status: "RUNNING", StartedAt: at,
		Members: []domain.FrozenSuiteMember{{Scenario: "a@v1", Required: true, ScenarioVersionHash: "h"}}}
	if err := d.CreateCampaignSuiteRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	s.Members = append(s.Members, domain.CampaignSuiteMember{Scenario: "b@v1"})
	if err := d.SaveCampaignSuite(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got, err := d.GetCampaignSuite(ctx, "gate"); err != nil || len(got.Members) != 2 {
		t.Fatalf("suite edit: %+v %v", got, err)
	}
	if err := d.InterruptRunningSuiteRuns(ctx, at); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetCampaignSuiteRun(ctx, "suite_1")
	if err != nil || len(got.Members) != 1 || got.Status != "INTERRUPTED" || got.Verdict != domain.VerdictFail {
		t.Fatalf("suite run: %+v %v", got, err)
	}
}
