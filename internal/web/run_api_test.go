package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

type runAPIData struct {
	DataSource
	cancelled []string
}

func (d *runAPIData) ReadyStatus() (bool, string) { return true, "" }
func (d *runAPIData) GetRun(_ context.Context, id string) (domain.Run, error) {
	return domain.Run{ID: id, Status: domain.RunCancelling}, nil
}
func (d *runAPIData) StartBuiltin(_ context.Context, target, pattern, _ string) (domain.Run, error) {
	return domain.Run{ID: "run_1", TargetID: target}, nil
}
func (d *runAPIData) StartScenario(context.Context, string, scenario.Scenario, string) (domain.Run, error) {
	return domain.Run{ID: "run_2"}, nil
}
func (d *runAPIData) CancelRun(_ context.Context, id string) error {
	d.cancelled = append(d.cancelled, id)
	return nil
}

// TestRunAPIStopAndBrowserGuard is AC-3 (OSC-493): any client stops a run the
// service owns through the API; a cross-site or non-JSON request is refused.
func TestRunAPIStopAndBrowserGuard(t *testing.T) {
	d := &runAPIData{}
	h, err := NewHandlerWithCampaign(version.Info{}, d, Security{}, false)
	if err != nil {
		t.Fatal(err)
	}
	do := func(path, ctype string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", ctype)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := do("/api/v1/runs/run_1/stop", "application/json", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "CANCELLING") {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
	if len(d.cancelled) != 1 {
		t.Fatalf("cancelled %v", d.cancelled)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"form post":    do("/api/v1/runs/run_1/stop", "application/x-www-form-urlencoded", nil),
		"cross site":   do("/api/v1/runs/run_1/stop", "application/json", map[string]string{"Sec-Fetch-Site": "cross-site"}),
		"other origin": do("/api/v1/runs/run_1/stop", "application/json", map[string]string{"Origin": "https://evil.example"}),
	} {
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", name, w.Code)
		}
	}
	if len(d.cancelled) != 1 {
		t.Fatal("a refused request stopped a run")
	}
	if w := do("/api/v1/runs", "application/json", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("start without target: %d", w.Code)
	}
}
