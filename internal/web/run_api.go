package web

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"sync"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

// runService is the correlation-run surface the CLI uses as a client of the
// service (OSC-493): the service owns every run, so start, status and stop
// work from any client.
type runService interface {
	StartBuiltin(context.Context, string, string, string) (domain.Run, error)
	StartScenario(context.Context, string, scenario.Scenario, string) (domain.Run, error)
	CancelRun(context.Context, string) error
}

var _ runService = (*appruntime.Runtime)(nil)

// registerRunAPI adds /api/v1/runs. POSTs need a JSON body and, from a
// browser, a same-origin request: a cross-site form cannot reach them.
func registerRunAPI(mux *http.ServeMux, data DataSource) {
	svc, ok := data.(runService)
	if !ok {
		return
	}
	post := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc("POST "+pattern, func(w http.ResponseWriter, r *http.Request) {
			if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" || !sameOrigin(r) {
				apiError(w, http.StatusForbidden, "json_same_origin_required", "send application/json from the same origin")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			h(w, r)
		})
	}
	// shortcut: request IDs live in memory, so a retry after a service restart
	// starts a new run; persist them in the ledger if that case matters.
	var startMu sync.Mutex
	byRequest := map[string]string{}
	post("/api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Target       string `json:"target"`
			PipelineMode string `json:"pipelineMode"`
			Builtin      string `json:"builtin,omitempty"`
			Scenario     string `json:"scenario,omitempty"` // a scenario document (YAML or JSON)
			// ClientRequestID makes a retried start return the existing run (OSC-495).
			ClientRequestID string `json:"clientRequestId,omitempty"`
		}
		if !decodeStrict(w, r, &body) {
			return
		}
		if body.ClientRequestID != "" {
			startMu.Lock()
			defer startMu.Unlock()
			if id, ok := byRequest[body.ClientRequestID]; ok {
				if run, err := data.GetRun(r.Context(), id); err == nil {
					apiData(w, http.StatusOK, run)
					return
				}
			}
		}
		if body.Target == "" || (body.Builtin == "") == (body.Scenario == "") {
			apiError(w, http.StatusBadRequest, "invalid_request", "target and exactly one of builtin or scenario are required")
			return
		}
		var run domain.Run
		var err error
		if body.Builtin != "" {
			run, err = svc.StartBuiltin(r.Context(), body.Target, body.Builtin, body.PipelineMode)
		} else {
			var doc scenario.Scenario
			if doc, err = scenario.Decode(strings.NewReader(body.Scenario)); err != nil {
				apiError(w, http.StatusBadRequest, "invalid_scenario", err.Error())
				return
			}
			run, err = svc.StartScenario(r.Context(), body.Target, doc, body.PipelineMode)
		}
		switch {
		case errors.Is(err, appruntime.ErrCampaignActive):
			apiError(w, http.StatusConflict, "target_reserved", err.Error())
		case err != nil:
			apiError(w, http.StatusUnprocessableEntity, "start_failed", err.Error())
		default:
			if body.ClientRequestID != "" {
				byRequest[body.ClientRequestID] = run.ID
			}
			apiData(w, http.StatusAccepted, run)
		}
	})
	post("/api/v1/runs/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, err := data.GetRun(r.Context(), id); err != nil {
			apiError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		if err := svc.CancelRun(r.Context(), id); err != nil {
			apiError(w, http.StatusConflict, "stop_refused", err.Error())
			return
		}
		run, err := data.GetRun(r.Context(), id)
		if err != nil {
			apiError(w, http.StatusInternalServerError, "status_failed", err.Error())
			return
		}
		apiData(w, http.StatusOK, run) // cleanup continues; poll GET until cleanup is final
	})
	mux.HandleFunc("GET /api/v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		run, err := data.GetRun(r.Context(), r.PathValue("id"))
		if err != nil {
			apiError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		apiData(w, http.StatusOK, run)
	})
	mux.HandleFunc("GET /api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f := domain.RunFilter{TargetID: q.Get("target"), Status: domain.RunStatus(q.Get("status")), Verdict: domain.Verdict(q.Get("verdict")),
			CleanupStatus: domain.CleanupStatus(q.Get("cleanup")), Pattern: q.Get("pattern")}
		runs, err := data.ListRuns(r.Context(), f)
		if err != nil {
			apiError(w, http.StatusInternalServerError, "list_failed", err.Error())
			return
		}
		apiData(w, http.StatusOK, runs)
	})
}
