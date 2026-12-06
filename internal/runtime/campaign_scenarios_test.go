package runtime

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
)

// OSC-491: a saved copy of a frozen built-in runs as that built-in; an edited
// native workload passes admission as custom and records its saved version.
func TestSavedCampaignScenarioVersionsRunThroughAdmission(t *testing.T) {
	e := newFakeEngine()
	r := openCampaignRuntime(t, t.TempDir(), e)
	defer r.Close()
	ctx := context.Background()
	frozen, err := os.ReadFile("../campaign/scenario/builtin/alerting-day@v3.yaml")
	if err != nil {
		t.Fatal(err)
	}
	v1, created, err := r.SaveCampaignScenario(ctx, frozen)
	if err != nil || !created || v1.Name != "alerting-day" || v1.Version != 1 {
		t.Fatalf("save: %+v %v %v", v1, created, err)
	}
	s, _, err := r.ResolveCampaignScenario(ctx, "alerting-day@1")
	builtin, _ := campaignscenario.Lookup("alerting-day@v3")
	if err != nil || s.Custom || s.Hash() != builtin.Hash() {
		t.Fatalf("unedited copy must be the frozen built-in: custom=%v %v", s.Custom, err)
	}

	edited := bytes.Replace(frozen, []byte("seed: 20261113"), []byte("seed: 7"), 1)
	v2, created, err := r.SaveCampaignScenario(ctx, edited)
	if err != nil || !created || v2.Version != 2 {
		t.Fatalf("edited save: %+v %v %v", v2, created, err)
	}
	if again, created, _ := r.SaveCampaignScenario(ctx, edited); created || again.Version != 2 {
		t.Fatalf("identical import added a version: %+v", again)
	}
	s, v, err := r.ResolveCampaignScenario(ctx, "alerting-day")
	if err != nil || !s.Custom || v.Version != 2 {
		t.Fatalf("latest edited version must run as custom: %+v %v", v, err)
	}
	c, err := r.StartCampaign(ctx, CampaignOptions{Scenario: s, Trigger: "cli", RunBy: "agent", ScenarioVersion: "2", ScenarioVersionHash: v.SHA256})
	if err != nil {
		t.Fatalf("edited native workload refused by admission: %v", err)
	}
	<-e.started
	got, err := r.database.GetCampaign(ctx, c.ID)
	if err != nil || !got.Custom || got.ScenarioID != "alerting-day" || got.ScenarioVersion != "2" || got.ScenarioVersionHash != v.SHA256 {
		t.Fatalf("campaign record: %+v %v", got, err)
	}
	close(e.release)

	if _, _, err := r.ResolveCampaignScenario(ctx, "alerting-day@9"); !errors.Is(err, ErrUnknownScenarioVersion) {
		t.Fatalf("missing version: %v", err)
	}
	exported, err := r.CampaignScenarioVersion(ctx, "alerting-day@1")
	if err != nil || !bytes.Equal(exported.Source, frozen) {
		t.Fatal("export must return the stored bytes")
	}
}

func TestBuiltinCampaignRecordsVersionAndHash(t *testing.T) {
	e := newFakeEngine()
	r := openCampaignRuntime(t, t.TempDir(), e)
	defer r.Close()
	sc := campaignscenario.AlertingDayV1()
	c, err := r.StartCampaign(context.Background(), CampaignOptions{Scenario: sc, Trigger: "cli", RunBy: "human"})
	if err != nil {
		t.Fatal(err)
	}
	<-e.started
	close(e.release)
	if c.ScenarioVersion != "v1" || c.ScenarioVersionHash != sc.Hash() {
		t.Fatalf("campaign=%+v", c)
	}
}
