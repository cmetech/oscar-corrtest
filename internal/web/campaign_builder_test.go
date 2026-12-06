package web

import (
	"archive/zip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/evidence"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

// builderData is a saved-scenario store for the builder routes (OSC-496).
type builderData struct {
	pageData2
	saved [][]byte
}

func (f *builderData) SaveCampaignScenario(_ context.Context, source []byte) (domain.CampaignScenarioVersion, bool, error) {
	f.saved = append(f.saved, source)
	file, err := campaignscenario.DecodeFile(strings.NewReader(string(source)))
	if err != nil {
		return domain.CampaignScenarioVersion{}, false, err
	}
	return domain.CampaignScenarioVersion{Name: file.ID, Version: len(f.saved), SHA256: "h"}, true, nil
}

func (f *builderData) CampaignScenarioVersion(_ context.Context, ref string) (domain.CampaignScenarioVersion, error) {
	if ref != "my-copy@1" {
		return domain.CampaignScenarioVersion{}, appruntime.ErrUnknownScenarioVersion
	}
	return domain.CampaignScenarioVersion{Name: "my-copy", Version: 1, Source: f.saved[0]}, nil
}

func (f *builderData) ResolveCampaignScenario(_ context.Context, ref string) (campaignscenario.Scenario, domain.CampaignScenarioVersion, error) {
	if ref != "my-copy@1" {
		return campaignscenario.Scenario{}, domain.CampaignScenarioVersion{}, appruntime.ErrUnknownScenarioVersion
	}
	s := campaignscenario.FunctionalV1()
	s.ID, s.Custom = "my-copy", true
	return s, domain.CampaignScenarioVersion{Name: "my-copy", Version: 1, SHA256: "h"}, nil
}

func (f *builderData) ExportCampaign(_ context.Context, _ string, dest string) (evidence.Result, error) {
	out, err := os.Create(dest) // #nosec G304 -- test temp path
	if err != nil {
		return evidence.Result{}, err
	}
	defer out.Close()
	z := zip.NewWriter(out)
	w, _ := z.Create("attachments/campaign-report.html")
	_, _ = w.Write([]byte("<h1>report c1</h1>"))
	return evidence.Result{Path: dest}, z.Close()
}

func jsonDo(t *testing.T, h http.Handler, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

// OSC-496 AC-1: clone a built-in, edit its steps as the form does, see the
// YAML, and save a new version.
func TestBuilderClonesEditsAndSavesNewVersion(t *testing.T) {
	f := &builderData{}
	h := NewHandlerWithData(version.Info{Version: "test"}, f)
	ref := campaignscenario.BuiltinFileRefs()[0]
	w, out := jsonDo(t, h, http.MethodGet, "/api/v1/campaign/scenario-sources/"+ref, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("clone status=%d %s", w.Code, w.Body)
	}
	model := out["data"].(map[string]any)["model"].(map[string]any)
	model["id"] = "my-copy"
	model["checks"] = []any{map[string]any{"name": "ticket-opened", "type": "check-ticket", "timeout": "2m", "expect": map[string]any{"alert": "X", "ticketed": true}}}

	w, out = jsonDo(t, h, http.MethodPost, "/api/v1/campaign/scenario-preview", map[string]any{"model": model})
	if w.Code != http.StatusOK {
		t.Fatalf("preview status=%d %s", w.Code, w.Body)
	}
	source := out["data"].(map[string]any)["source"].(string)
	for _, want := range []string{"id: my-copy", "name: ticket-opened", "timeout: 2m"} {
		if !strings.Contains(source, want) {
			t.Fatalf("YAML pane missing %q:\n%s", want, source)
		}
	}
	w, out = jsonDo(t, h, http.MethodPost, "/api/v1/campaign/scenarios", map[string]any{"source": source})
	if w.Code != http.StatusCreated || len(f.saved) != 1 || out["data"].(map[string]any)["ref"] != "my-copy@1" {
		t.Fatalf("save status=%d saved=%d %s", w.Code, len(f.saved), w.Body)
	}
	// A saved version can be cloned again.
	if w, out = jsonDo(t, h, http.MethodGet, "/api/v1/campaign/scenario-sources/my-copy@1", nil); w.Code != http.StatusOK || out["data"].(map[string]any)["model"].(map[string]any)["id"] != "my-copy" {
		t.Fatalf("saved clone status=%d %s", w.Code, w.Body)
	}
}

// OSC-496 AC-1: the "edit as YAML" switch sends YAML back and gets the form model.
func TestBuilderPreviewParsesYAMLIntoModel(t *testing.T) {
	h := NewHandlerWithData(version.Info{Version: "test"}, &builderData{})
	raw, _ := campaignscenario.BuiltinSource(campaignscenario.BuiltinFileRefs()[0])
	w, out := jsonDo(t, h, http.MethodPost, "/api/v1/campaign/scenario-preview", map[string]any{"source": string(raw)})
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d %s", w.Code, w.Body)
	}
	if out["data"].(map[string]any)["model"].(map[string]any)["kind"] != "CampaignScenario" {
		t.Fatalf("model=%v", out["data"])
	}
}

// OSC-496 AC-2: an invalid edit shows the field error and is not saved.
func TestBuilderRefusesInvalidScenarioWithFieldError(t *testing.T) {
	f := &builderData{}
	h := NewHandlerWithData(version.Info{Version: "test"}, f)
	raw, _ := campaignscenario.BuiltinSource(campaignscenario.BuiltinFileRefs()[0])
	_, out := jsonDo(t, h, http.MethodPost, "/api/v1/campaign/scenario-preview", map[string]any{"source": string(raw)})
	model := out["data"].(map[string]any)["model"].(map[string]any)
	model["checks"] = []any{map[string]any{"name": "bad", "type": "bogus"}}
	w, out := jsonDo(t, h, http.MethodPost, "/api/v1/campaign/scenario-preview", map[string]any{"model": model})
	msg, _ := out["error"].(map[string]any)["message"].(string)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(msg, "checks[0].type") {
		t.Fatalf("preview status=%d %s", w.Code, w.Body)
	}
	w, _ = jsonDo(t, h, http.MethodPost, "/api/v1/campaign/scenarios", map[string]any{"source": "apiVersion: corrtest.oscar/v1alpha1\nkind: CampaignScenario\nid: x\nversion: v1\nphases: []\nchecks:\n- name: bad\n  type: bogus\n"})
	if w.Code != http.StatusUnprocessableEntity || len(f.saved) != 0 {
		t.Fatalf("save status=%d saved=%d", w.Code, len(f.saved))
	}
}

// OSC-496 AC-0: the builder's Start calls the saved-version start API, recorded as a UI start.
func TestBuilderStartUsesSavedVersionStartAPI(t *testing.T) {
	f := &builderData{}
	h := NewHandlerWithData(version.Info{Version: "test"}, f)
	w, _ := jsonDo(t, h, http.MethodPost, "/api/v1/campaign/runs", map[string]any{"scenario": "my-copy@1", "runBy": "human", "trigger": "ui"})
	if w.Code != http.StatusAccepted || len(f.started) != 1 {
		t.Fatalf("status=%d %s", w.Code, w.Body)
	}
	if o := f.started[0]; o.Trigger != "ui" || o.RunBy != "human" || o.ScenarioVersion != "1" || o.Scenario.ID != "my-copy" {
		t.Fatalf("options=%+v", o)
	}
	if w, _ := jsonDo(t, h, http.MethodPost, "/api/v1/campaign/runs", map[string]any{"scenario": "my-copy@1", "trigger": "cron"}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad trigger status=%d", w.Code)
	}
	js, err := assets.ReadFile("static/js/campaign-builder.js")
	if err != nil || !strings.Contains(string(js), "/api/v1/campaign/runs") || !strings.Contains(string(js), "'ui'") {
		t.Fatalf("builder script does not start through the saved-version API: %v", err)
	}
	g := httptest.NewRecorder()
	h.ServeHTTP(g, httptest.NewRequest(http.MethodGet, "/campaigns/builder", nil))
	if g.Code != http.StatusOK || !strings.Contains(g.Body.String(), "data-campaign-builder") || !strings.Contains(g.Body.String(), campaignscenario.BuiltinFileRefs()[0]) {
		t.Fatalf("builder page status=%d", g.Code)
	}
}

// OSC-496 AC-3: per-lane and per-step progress from the campaign events.
func TestCampaignProgressRowsFromEvents(t *testing.T) {
	ev := func(seq int, typ, summary, detail string) domain.CampaignEvent {
		return domain.CampaignEvent{Sequence: seq, Type: typ, Summary: summary, Detail: json.RawMessage(detail)}
	}
	rows := campaignProgress([]domain.CampaignEvent{
		ev(1, "campaign.t0", "lane started", ""),
		ev(2, "campaign.step", "setup make-rule: passed", `{"section":"setup","name":"make-rule","status":"passed"}`),
		ev(3, "campaign.correlation", "flood x: boom", ""),
		ev(4, "campaign.step", "checks t: failed", `{"section":"checks","name":"t","status":"failed"}`),
		ev(5, "campaign.correlation", "flood y: later", ""),
		ev(6, "campaign.cleanup", "not a lane", ""),
	})
	want := []progressRow{
		{Kind: "lane", Name: "load", Status: "lane started"},
		{Kind: "step", Name: "setup make-rule", Status: "passed"},
		{Kind: "lane", Name: "correlation", Status: "flood y: later"},
		{Kind: "step", Name: "checks t", Status: "failed"},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows=%+v", rows)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Fatalf("row %d = %+v, want %+v", i, rows[i], want[i])
		}
	}
}

// OSC-496 AC-3/AC-4: the run page shows progress and a stop button while
// running, and links the evidence bundle and HTML report once finished.
func TestCampaignPageProgressStopAndReportLinks(t *testing.T) {
	f := &builderData{pageData2: pageData2{campaigns: map[string]domain.Campaign{
		"c1": {ID: "c1", Status: domain.CampaignRunning},
		"c2": {ID: "c2", Status: domain.CampaignCompleted},
	}}}
	h := NewHandlerWithData(version.Info{Version: "test"}, f)
	g := httptest.NewRecorder()
	h.ServeHTTP(g, httptest.NewRequest(http.MethodGet, "/campaigns/c1", nil))
	if body := g.Body.String(); !strings.Contains(body, "data-campaign-progress") || !strings.Contains(body, `action="/campaigns/c1/stop"`) || strings.Contains(body, "/campaigns/c1/report") {
		t.Fatalf("running page: %s", body)
	}
	g = httptest.NewRecorder()
	h.ServeHTTP(g, httptest.NewRequest(http.MethodGet, "/campaigns/c2", nil))
	if body := g.Body.String(); !strings.Contains(body, `href="/campaigns/c2/bundle"`) || !strings.Contains(body, `href="/campaigns/c2/report"`) {
		t.Fatalf("finished page lacks links: %s", body)
	}
	g = httptest.NewRecorder()
	h.ServeHTTP(g, httptest.NewRequest(http.MethodGet, "/campaigns/c2/report", nil))
	if g.Code != http.StatusOK || !strings.HasPrefix(g.Header().Get("Content-Type"), "text/html") || !strings.Contains(g.Body.String(), "report c1") ||
		!strings.Contains(g.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("report status=%d ct=%q", g.Code, g.Header().Get("Content-Type"))
	}
}
