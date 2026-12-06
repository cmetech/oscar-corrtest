package web

import (
	"context"
	"net/http"
	"testing"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
)

type savedScenarioData struct{ fakeDataSourceForCampaign }

func (f *savedScenarioData) ResolveCampaignScenario(_ context.Context, ref string) (campaignscenario.Scenario, domain.CampaignScenarioVersion, error) {
	if ref != "my-soak@2" {
		return campaignscenario.Scenario{}, domain.CampaignScenarioVersion{}, appruntime.ErrUnknownScenarioVersion
	}
	s := campaignscenario.FunctionalV1()
	s.ID, s.Custom = "my-soak", true
	return s, domain.CampaignScenarioVersion{Name: "my-soak", Version: 2, SHA256: "abc"}, nil
}

// OSC-491 AC-2/AC-4: a saved version reaches StartCampaign with its version identity.
func TestCampaignAPIStartsSavedScenarioVersion(t *testing.T) {
	t.Parallel()
	data := &savedScenarioData{}
	h := campaignServer(t, data, false)
	if w := apiDo(h, http.MethodPost, "/api/v1/campaign/runs", `{"scenario":"my-soak@2"}`, true, nil); w.Code != http.StatusAccepted {
		t.Fatalf("status=%d %s", w.Code, w.Body)
	}
	if g := data.started; len(g) != 1 || g[0].Scenario.ID != "my-soak" || !g[0].Scenario.Custom || g[0].ScenarioVersion != "2" || g[0].ScenarioVersionHash != "abc" {
		t.Fatalf("started=%+v", g)
	}
	if w := apiDo(h, http.MethodPost, "/api/v1/campaign/runs", `{"scenario":"my-soak@3"}`, true, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown version status=%d", w.Code)
	}
}
