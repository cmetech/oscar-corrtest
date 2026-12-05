package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

func TestLineHasRunScenarioVerdictDuration_AC2(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(125 * time.Second)
	line := Line(domain.Run{ID: "crt_01", Status: domain.RunCompleted, Verdict: domain.VerdictFail, StartedAt: &start, EndedAt: &end}, "builtin:flood")
	if line != "CorrTest run crt_01 (builtin:flood): FAIL in 2m5s" {
		t.Fatalf("line=%q", line)
	}
	if got := Line(domain.Run{ID: "crt_02", Status: domain.RunInterrupted}, ""); got != "CorrTest run crt_02 (unknown scenario): INTERRUPTED in unknown duration" {
		t.Fatalf("line=%q", got)
	}
}

func TestPostSendsOneTextLine_AC2(t *testing.T) {
	var body map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("method=%s type=%s", r.Method, r.Header.Get("Content-Type"))
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
	}))
	defer server.Close()
	if err := Post(context.Background(), server.Client(), server.URL+"/services/T/B/secret", "hello"); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 || body["text"] != "hello" {
		t.Fatalf("body=%v", body)
	}
}

func TestPostErrorsNeverContainWebhookURL_AC3_AC4(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid_token", http.StatusForbidden)
	}))
	url := server.URL + "/services/T/B/secret"
	err := Post(context.Background(), server.Client(), url, "x")
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err=%v", err)
	}
	server.Close()
	err = Post(context.Background(), server.Client(), url, "x")
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), server.URL) {
		t.Fatalf("transport err=%v", err)
	}
}

func TestCampaignLineHasIDScenarioVerdictDuration(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	c := domain.Campaign{ID: "camp_01", ScenarioID: "alerting-day@v4", Status: domain.CampaignCompleted, Verdict: domain.VerdictPass, StartedAt: start, EndedAt: start.Add(150 * time.Minute)}
	if got := CampaignLine(c); got != "CorrTest campaign camp_01 (alerting-day@v4): PASS in 2h30m0s" {
		t.Fatalf("line=%q", got)
	}
}
