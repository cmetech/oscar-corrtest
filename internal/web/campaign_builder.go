package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
	"gopkg.in/yaml.v3"
)

// campaignScenarioStore saves and reads campaign scenario versions (OSC-491).
type campaignScenarioStore interface {
	SaveCampaignScenario(context.Context, []byte) (domain.CampaignScenarioVersion, bool, error)
	CampaignScenarioVersion(context.Context, string) (domain.CampaignScenarioVersion, error)
}

var _ campaignScenarioStore = (*appruntime.Runtime)(nil)

// registerBuilderRoutes adds the UI scenario builder's JSON API (OSC-496):
// clone a source, preview a form edit as YAML (or YAML as a form model), and
// save a new version. Every answer is validated by the scenario file decoder,
// so the builder shows the same field errors the CLI and the save do.
func registerBuilderRoutes(mux *http.ServeMux, data DataSource, post func(string, func(http.ResponseWriter, *http.Request, string))) {
	store, ok := data.(campaignScenarioStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/campaign/scenario-sources/{ref}", func(w http.ResponseWriter, r *http.Request) {
		ref := r.PathValue("ref")
		raw, ok := campaignscenario.BuiltinSource(ref)
		if !ok {
			v, err := store.CampaignScenarioVersion(r.Context(), ref)
			if err != nil {
				apiError(w, http.StatusNotFound, "unknown_scenario", "no built-in or saved scenario "+ref)
				return
			}
			raw = v.Source
		}
		model, err := yamlModel(raw)
		if err != nil {
			apiError(w, http.StatusUnprocessableEntity, "invalid_scenario", err.Error())
			return
		}
		apiData(w, http.StatusOK, map[string]any{"ref": ref, "source": string(raw), "model": model})
	})
	post("/api/v1/campaign/scenario-preview", func(w http.ResponseWriter, r *http.Request, _ string) {
		var body struct {
			Source string          `json:"source,omitempty"`
			Model  json.RawMessage `json:"model,omitempty"`
		}
		if !decodeStrict(w, r, &body) {
			return
		}
		source := []byte(body.Source)
		if len(body.Model) > 0 {
			var err error
			if source, err = modelYAML(body.Model); err != nil {
				apiError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
		}
		if _, err := campaignscenario.DecodeFile(bytes.NewReader(source)); err != nil {
			apiError(w, http.StatusUnprocessableEntity, "invalid_scenario", err.Error())
			return
		}
		model, err := yamlModel(source)
		if err != nil {
			apiError(w, http.StatusUnprocessableEntity, "invalid_scenario", err.Error())
			return
		}
		apiData(w, http.StatusOK, map[string]any{"source": string(source), "model": model})
	})
	post("/api/v1/campaign/scenarios", func(w http.ResponseWriter, r *http.Request, _ string) {
		var body struct {
			Source string `json:"source"`
		}
		if !decodeStrict(w, r, &body) {
			return
		}
		if _, err := campaignscenario.DecodeFile(strings.NewReader(body.Source)); err != nil {
			apiError(w, http.StatusUnprocessableEntity, "invalid_scenario", err.Error())
			return
		}
		v, created, err := store.SaveCampaignScenario(r.Context(), []byte(body.Source))
		if err != nil {
			apiError(w, http.StatusUnprocessableEntity, "invalid_scenario", err.Error())
			return
		}
		status := http.StatusOK // identical bytes return the existing version
		if created {
			status = http.StatusCreated
		}
		apiData(w, status, map[string]any{"ref": fmt.Sprintf("%s@%d", v.Name, v.Version), "name": v.Name, "version": v.Version, "sha256": v.SHA256, "created": created})
	})
}

// yamlModel is a scenario file as a JSON-ready tree for the form.
func yamlModel(source []byte) (any, error) {
	var v any
	if err := yaml.Unmarshal(source, &v); err != nil {
		return nil, fmt.Errorf("campaign scenario: %w", err)
	}
	return v, nil
}

// modelYAML renders the form's JSON tree as YAML. Integers stay integers
// (a seed is int64, beyond float64 precision); durations are already strings.
func modelYAML(raw json.RawMessage) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("invalid model: %w", err)
	}
	return yaml.Marshal(numbers(v))
}

func numbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return f
	case map[string]any:
		for k, x := range t {
			t[k] = numbers(x)
		}
	case []any:
		for i, x := range t {
			t[i] = numbers(x)
		}
	}
	return v
}

// progressRow is one lane or step on the live run page (OSC-496 AC-3).
type progressRow struct {
	Kind, Name, Status string
}

// laneEvents maps lane-scoped campaign event types to their lane.
var laneEvents = map[string]string{
	"campaign.t0": "load", "campaign.correlation": "correlation", "campaign.resend": "resend", "campaign.ticket": "resend",
	"campaign.breaker": "breaker", "campaign.fingerprint": "fingerprint", "campaign.maintenance": "maintenance",
	"campaign.receivers": "receivers", "campaign.report": "report", "campaign.isolation": "dead target",
	"native.ordinary.observed": "native workload", "native.ordinary.wire": "native workload",
}

// progressKey names the lane or step an event reports on, if any.
func progressKey(e domain.CampaignEvent) (kind, name, status string) {
	if e.Type == "campaign.step" {
		var d struct{ Section, Name, Status string }
		if json.Unmarshal(e.Detail, &d) == nil && d.Name != "" {
			return "step", d.Section + " " + d.Name, d.Status
		}
		return "", "", ""
	}
	if lane, ok := laneEvents[e.Type]; ok {
		return "lane", lane, e.Summary
	}
	return "", "", ""
}

// campaignProgress keeps the latest status of each lane and step, in first-seen order.
// shortcut: built from the recent events the view carries; the live stream adds later ones.
func campaignProgress(events []domain.CampaignEvent) []progressRow {
	var rows []progressRow
	at := map[[2]string]int{}
	for _, e := range events {
		kind, name, status := progressKey(e)
		if kind == "" {
			continue
		}
		k := [2]string{kind, name}
		if i, ok := at[k]; ok {
			rows[i].Status = status
			continue
		}
		at[k] = len(rows)
		rows = append(rows, progressRow{Kind: kind, Name: name, Status: status})
	}
	return rows
}

// writeCampaignReport serves the HTML report from the campaign's evidence
// bundle, sandboxed so the report cannot run script in the UI origin.
func writeCampaignReport(w http.ResponseWriter, r *http.Request, x campaignExporter, id string) {
	dir, err := os.MkdirTemp("", "oscar-corrtest-report-*")
	if err != nil {
		http.Error(w, "report unavailable", http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(dir)
	dest := filepath.Join(dir, "campaign.zip")
	if _, err := x.ExportCampaign(r.Context(), id, dest); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	z, err := zip.OpenReader(dest)
	if err != nil {
		http.Error(w, "report unavailable", http.StatusInternalServerError)
		return
	}
	defer z.Close()
	for _, f := range z.File {
		if path.Base(f.Name) != "campaign-report.html" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			break
		}
		defer rc.Close()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.Copy(w, io.LimitReader(rc, 64<<20))
		return
	}
	http.Error(w, "report not in the evidence bundle", http.StatusNotFound)
}
