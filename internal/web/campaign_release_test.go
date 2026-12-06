package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/campaign/precheck"
	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

type releaseData struct {
	pageData2
	campaignReleaseAPI // unset methods panic: only the ones below are used
	favorites          []string
	pinned             []string
}

func (f *releaseData) CampaignFavorites(context.Context) ([]string, error) { return f.favorites, nil }
func (f *releaseData) SetCampaignFavorite(_ context.Context, s string, starred bool) error {
	if starred {
		f.favorites = append(f.favorites, s)
	}
	return nil
}
func (f *releaseData) PinScenarioBaseline(_ context.Context, id, base string) (score.BaselineReport, error) {
	if base == "bad" {
		return score.BaselineReport{}, appruntime.ErrBaselineRejected
	}
	f.pinned = append(f.pinned, id+"<-"+base)
	return score.BaselineReport{Level: score.LevelScenario, BaselineID: base, Pinned: true}, nil
}

// AC-1: a starred scenario is listed first with a one-click pre-check.
func TestFavoriteScenarioListedFirstWithOneClickRun(t *testing.T) {
	f := &releaseData{}
	h := NewHandlerWithData(version.Info{Version: "test"}, f)
	if w := csrfPost(t, h, "/campaigns/favorites", url.Values{"scenario": {"delivery-retry@v1"}, "starred": {"true"}}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("star status=%d %s", w.Code, w.Body)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/campaigns", nil))
	body := w.Body.String()
	fav := strings.Index(body, "Run pre-checks: delivery-retry@v1")
	if fav < 0 || !strings.Contains(body, `<option value="delivery-retry@v1">`) {
		t.Fatalf("favorite not shown: %s", body)
	}
	if first := strings.Index(body, "<option value="); first < 0 || !strings.HasPrefix(body[first:], `<option value="delivery-retry@v1"`) {
		t.Fatal("favorite is not first in the scenario list")
	}
	if w := csrfPost(t, h, "/campaigns/favorites", url.Values{"scenario": {"nope@v9"}, "starred": {"true"}}, true); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown scenario starred: %d", w.Code)
	}
}

// AC-4: the start form passes the release label to the run.
func TestStartFormPassesReleaseLabel(t *testing.T) {
	f := &releaseData{pageData2: pageData2{checks: []precheck.Result{{ID: "B1", Tier: precheck.Blocking, Status: precheck.Pass}}}}
	h := NewHandlerWithData(version.Info{Version: "test"}, f)
	if w := csrfPost(t, h, "/campaigns/start", url.Values{"precheck": {"pc"}, "release_label": {" 26.4.7-rc3 "}}, true); w.Code != http.StatusSeeOther || len(f.started) != 1 || f.started[0].ReleaseLabel != "26.4.7-rc3" {
		t.Fatalf("status=%d started=%+v", w.Code, f.started)
	}
}

// AC-5, AC-6: the run page shows "no baseline"; a rejected pin returns the reason.
func TestBaselineShownAndPinRejected(t *testing.T) {
	f := &releaseData{pageData2: pageData2{campaigns: map[string]domain.Campaign{"c1": {ID: "c1", Status: domain.CampaignCompleted, ReleaseLabel: "26.4.7",
		Baseline: json.RawMessage(`{"level":"scenario","noBaseline":true}`)}}}}
	h := NewHandlerWithData(version.Info{Version: "test"}, f)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/campaigns/c1", nil))
	if !strings.Contains(w.Body.String(), "no baseline") || !strings.Contains(w.Body.String(), "26.4.7") {
		t.Fatalf("run page: %s", w.Body)
	}
	if w := apiDo(h, http.MethodPost, "/api/v1/campaign/runs/c1/baseline", `{"baselineId":"bad"}`, true, nil); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "baseline_rejected") {
		t.Fatalf("bad pin: %d %s", w.Code, w.Body)
	}
	if w := apiDo(h, http.MethodPost, "/api/v1/campaign/runs/c1/baseline", `{"baselineId":"c0","level":"scenario"}`, true, nil); w.Code != http.StatusOK || len(f.pinned) != 1 {
		t.Fatalf("pin: %d %s", w.Code, w.Body)
	}
}
