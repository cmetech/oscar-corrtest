package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
)

// campaignReleaseAPI is favorites, saved suites, release labels and baselines (OSC-497).
type campaignReleaseAPI interface {
	SetCampaignFavorite(context.Context, string, bool) error
	CampaignFavorites(context.Context) ([]string, error)
	SaveCampaignSuite(context.Context, domain.CampaignSuite) (domain.CampaignSuite, error)
	CampaignSuites(context.Context) ([]domain.CampaignSuite, error)
	StartCampaignSuite(context.Context, string, appruntime.SuiteOptions) (domain.CampaignSuiteRun, error)
	CampaignSuiteRuns(context.Context, string) ([]domain.CampaignSuiteRun, error)
	CampaignSuiteRun(context.Context, string) (domain.CampaignSuiteRun, error)
	CorrectReleaseLabel(context.Context, string, string, string) error
	PinScenarioBaseline(context.Context, string, string) (score.BaselineReport, error)
	PinQualificationBaseline(context.Context, string, score.Comparison) (score.BaselineReport, error)
}

var _ campaignReleaseAPI = (*appruntime.Runtime)(nil)

func registerCampaignReleaseRoutes(mux *http.ServeMux, ctl campaignController, x campaignReleaseAPI, post func(string, func(http.ResponseWriter, *http.Request, string))) {
	const base = "/api/v1/campaign"
	mux.HandleFunc("GET "+base+"/favorites", func(w http.ResponseWriter, r *http.Request) {
		list, err := x.CampaignFavorites(r.Context())
		if err != nil {
			apiError(w, http.StatusInternalServerError, "list_failed", err.Error())
			return
		}
		apiData(w, http.StatusOK, append([]string{}, list...))
	})
	post(base+"/favorites", func(w http.ResponseWriter, r *http.Request, _ string) {
		var body struct {
			Scenario string `json:"scenario"`
			Starred  bool   `json:"starred"`
		}
		if !decodeStrict(w, r, &body) {
			return
		}
		if err := x.SetCampaignFavorite(r.Context(), body.Scenario, body.Starred); err != nil {
			apiError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		apiData(w, http.StatusOK, body)
	})
	mux.HandleFunc("GET "+base+"/suites", func(w http.ResponseWriter, r *http.Request) {
		list, err := x.CampaignSuites(r.Context())
		if err != nil {
			apiError(w, http.StatusInternalServerError, "list_failed", err.Error())
			return
		}
		apiData(w, http.StatusOK, append([]domain.CampaignSuite{}, list...))
	})
	post(base+"/suites", func(w http.ResponseWriter, r *http.Request, _ string) {
		var body domain.CampaignSuite
		if !decodeStrict(w, r, &body) {
			return
		}
		s, err := x.SaveCampaignSuite(r.Context(), body)
		if err != nil {
			apiError(w, http.StatusBadRequest, "invalid_suite", err.Error())
			return
		}
		apiData(w, http.StatusOK, s)
	})
	post(base+"/suites/{name}/runs", func(w http.ResponseWriter, r *http.Request, identity string) {
		var body struct {
			ReleaseLabel string                     `json:"releaseLabel"`
			RunBy        string                     `json:"runBy"`
			Provenance   *domain.CampaignProvenance `json:"provenance"`
		}
		if !decodeStrict(w, r, &body) {
			return
		}
		if body.RunBy == "" {
			body.RunBy = "agent"
		}
		if body.RunBy != "agent" && body.RunBy != "human" {
			apiError(w, http.StatusBadRequest, "invalid_request", "runBy must be agent or human")
			return
		}
		run, err := x.StartCampaignSuite(r.Context(), r.PathValue("name"), appruntime.SuiteOptions{
			ReleaseLabel: body.ReleaseLabel, Trigger: "cli", TriggerIdentity: identity, RunBy: body.RunBy, Provenance: body.Provenance})
		switch {
		case errors.Is(err, appruntime.ErrSuiteNotFound):
			apiError(w, http.StatusNotFound, "not_found", err.Error())
		case errors.Is(err, appruntime.ErrReleaseLabel):
			apiError(w, http.StatusBadRequest, "invalid_release_label", err.Error())
		case errors.Is(err, appruntime.ErrSuiteActive):
			apiError(w, http.StatusConflict, "suite_active", err.Error())
		case err != nil:
			apiError(w, http.StatusBadRequest, "start_failed", err.Error())
		default:
			apiData(w, http.StatusAccepted, run)
		}
	})
	mux.HandleFunc("GET "+base+"/suite-runs", func(w http.ResponseWriter, r *http.Request) {
		list, err := x.CampaignSuiteRuns(r.Context(), r.URL.Query().Get("suite"))
		if err != nil {
			apiError(w, http.StatusInternalServerError, "list_failed", err.Error())
			return
		}
		apiData(w, http.StatusOK, append([]domain.CampaignSuiteRun{}, list...))
	})
	mux.HandleFunc("GET "+base+"/suite-runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		run, err := x.CampaignSuiteRun(r.Context(), r.PathValue("id"))
		switch {
		case errors.Is(err, appruntime.ErrSuiteNotFound):
			apiError(w, http.StatusNotFound, "not_found", err.Error())
		case err != nil:
			apiError(w, http.StatusInternalServerError, "status_failed", err.Error())
		default:
			apiData(w, http.StatusOK, run)
		}
	})
	post(base+"/runs/{id}/release-label", func(w http.ResponseWriter, r *http.Request, identity string) {
		var body struct {
			ReleaseLabel string `json:"releaseLabel"`
		}
		if !decodeStrict(w, r, &body) {
			return
		}
		err := x.CorrectReleaseLabel(r.Context(), r.PathValue("id"), body.ReleaseLabel, identity)
		switch {
		case errors.Is(err, appruntime.ErrCampaignNotFound):
			apiError(w, http.StatusNotFound, "not_found", err.Error())
		case errors.Is(err, appruntime.ErrReleaseLabel):
			apiError(w, http.StatusBadRequest, "invalid_release_label", err.Error())
		case err != nil:
			apiError(w, http.StatusInternalServerError, "update_failed", err.Error())
		default:
			apiData(w, http.StatusOK, body)
		}
	})
	post(base+"/runs/{id}/baseline", func(w http.ResponseWriter, r *http.Request, _ string) {
		var body struct {
			BaselineID string `json:"baselineId"`
			Level      string `json:"level"`
		}
		if !decodeStrict(w, r, &body) {
			return
		}
		id := r.PathValue("id")
		var rep score.BaselineReport
		var err error
		switch body.Level {
		case "", score.LevelScenario:
			rep, err = x.PinScenarioBaseline(r.Context(), id, body.BaselineID)
		case score.LevelQualification:
			rep, err = pinQualification(r.Context(), ctl, x, id, body.BaselineID)
		default:
			apiError(w, http.StatusBadRequest, "invalid_request", "level must be scenario or qualification")
			return
		}
		switch {
		case errors.Is(err, appruntime.ErrCampaignNotFound):
			apiError(w, http.StatusNotFound, "not_found", err.Error())
		case errors.Is(err, appruntime.ErrBaselineRejected), errors.Is(err, score.ErrIncompatibleComparison):
			apiError(w, http.StatusUnprocessableEntity, "baseline_rejected", err.Error())
		case err != nil:
			apiError(w, http.StatusInternalServerError, "pin_failed", err.Error())
		default:
			apiData(w, http.StatusOK, rep)
		}
	})
}

// pinQualification checks the pin with the unchanged qualification comparer:
// the baseline as the one reference, the run as the candidate, in the mode
// the run's recorded role belongs to. A custom run is never comparable here.
func pinQualification(ctx context.Context, ctl campaignController, x campaignReleaseAPI, id, baselineID string) (score.BaselineReport, error) {
	view, err := ctl.CampaignStatus(ctx, id)
	if err != nil {
		return score.BaselineReport{}, err
	}
	mode := score.ControlBeforeAfter
	if view.Options != nil && view.Options.Provenance != nil {
		switch view.Options.Provenance.Role {
		case domain.CampaignConfiguredPolicyReference, domain.CampaignConfiguredPolicyCandidate:
			mode = score.ConfiguredPolicy
		}
	}
	cmp, err := compareCampaigns(ctx, ctl, campaignComparisonRequest{candidateIDs: []string{id}, referenceIDs: []string{baselineID},
		scenarioHash: view.Campaign.ScenarioHash, mode: mode})
	if err != nil {
		return score.BaselineReport{}, err
	}
	return x.PinQualificationBaseline(ctx, id, cmp)
}
