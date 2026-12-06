package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

func TestCampaignScenarioVersionsAreImmutableAndDeduplicated(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	at := time.Now()
	docs := json.RawMessage(`{"setA[0]":{"name":"x"}}`)
	v1, created, err := d.SaveCampaignScenarioVersion(ctx, "s", []byte("a: 1\n"), docs, at)
	if err != nil || !created || v1.Version != 1 || string(v1.Documents) != string(docs) {
		t.Fatalf("first save: %+v %v %v", v1, created, err)
	}
	v2, created, err := d.SaveCampaignScenarioVersion(ctx, "s", []byte("a: 2\n"), docs, at)
	if err != nil || !created || v2.Version != 2 {
		t.Fatalf("new content: %+v %v %v", v2, created, err)
	}
	again, created, err := d.SaveCampaignScenarioVersion(ctx, "s", []byte("a: 1\n"), docs, at)
	if err != nil || created || again.Version != 1 {
		t.Fatalf("identical content must not add a version: %+v %v %v", again, created, err)
	}
	if other, _, err := d.SaveCampaignScenarioVersion(ctx, "t", []byte("a: 1\n"), docs, at); err != nil || other.Version != 1 {
		t.Fatalf("versions are per name: %+v %v", other, err)
	}
	latest, err := d.GetCampaignScenarioVersion(ctx, "s", 0)
	if err != nil || latest.Version != 2 || !bytes.Equal(latest.Source, []byte("a: 2\n")) {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	if _, err := d.GetCampaignScenarioVersion(ctx, "s", 9); err != ErrNotFound {
		t.Fatalf("missing version: %v", err)
	}
	for _, q := range []string{`UPDATE campaign_scenario_versions SET source=x'00'`, `DELETE FROM campaign_scenario_versions`} {
		if _, err := d.db.ExecContext(ctx, q); err == nil {
			t.Fatalf("%s must be refused", q)
		}
	}
}

func TestCampaignRecordsScenarioVersion(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	c := domain.Campaign{ID: "camp_v", ScenarioID: "s", ScenarioHash: "h", ScenarioVersion: "3", ScenarioVersionHash: "vh", Custom: true,
		Trigger: "cli", RunBy: "agent", TriggerIdentity: "x", Status: domain.CampaignPrecheck, StartedAt: time.Now().UTC()}
	if err := d.CreateCampaign(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetCampaign(ctx, "camp_v")
	if err != nil || got.ScenarioVersion != "3" || got.ScenarioVersionHash != "vh" {
		t.Fatalf("got %+v %v", got, err)
	}
}
